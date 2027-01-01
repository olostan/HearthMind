"""Loopback inference service: OpenAI-compatible /v1/embeddings and /v1/ocr.

Request text, images and recognised text are never logged."""

from __future__ import annotations

import argparse
import ipaddress
import json
import logging
import os
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import numpy as np

from . import models
from .processors.common import BadInput, onnx_session

MAX_BODY = 2 * 1024 * 1024
MAX_IMAGE = 20 * 1024 * 1024
IMAGE_TYPES = ("image/jpeg", "image/png")
MAX_INPUTS = 64
MAX_TOKENS = 1024


class Embedder:
    def __init__(self, name: str | None = None):
        from tokenizers import Tokenizer

        self.name = name or models.selected("embed")
        base = models.path_of(self.name, "onnx")
        self.model_id = models.rev_of(self.name)
        self.e5 = "e5" in self.name
        self.tokenizer = Tokenizer.from_file(str(base / "tokenizer.json"))
        self.tokenizer.enable_truncation(512 if self.e5 else MAX_TOKENS)
        pad = "<pad>"
        self.tokenizer.enable_padding(pad_id=self.tokenizer.token_to_id(pad), pad_token=pad)
        self.session = onnx_session(base / "model.onnx")
        self.inputs = {i.name for i in self.session.get_inputs()}
        self.outputs = [o.name for o in self.session.get_outputs()]
        self._lock = threading.Lock()

    def __call__(self, texts: list[str], input_type: str | None = None) -> np.ndarray:
        if self.e5:  # E5 was trained with these prefixes
            prefix = "passage: " if input_type == "passage" else "query: "
            texts = [prefix + t for t in texts]
        vectors = []
        with self._lock:
            for start in range(0, len(texts), 8):
                encoded = self.tokenizer.encode_batch(texts[start:start + 8])
                ids = np.array([e.ids for e in encoded], np.int64)
                mask = np.array([e.attention_mask for e in encoded], np.int64)
                feed = {"input_ids": ids, "attention_mask": mask}
                if "token_type_ids" in self.inputs:
                    feed["token_type_ids"] = np.zeros_like(ids)
                pooled_name = next((n for n in self.outputs
                                    if n in ("sentence_embedding", "dense_vecs")), None)
                if pooled_name:
                    pooled = self.session.run([pooled_name], feed)[0]
                else:
                    hidden = self.session.run([self.outputs[0]], feed)[0]
                    if self.e5:  # mean pooling
                        weights = mask[:, :, None].astype(np.float32)
                        pooled = (hidden * weights).sum(1) / weights.sum(1)
                    else:  # BGE-M3 dense vector is the CLS token
                        pooled = hidden[:, 0]
                norms = np.linalg.norm(pooled, axis=1, keepdims=True)
                vectors.append(pooled / np.maximum(norms, 1e-12))
        return np.concatenate(vectors)


class LazyOCR:
    """Loads the OCR models on first use, so embeddings work without them installed."""

    def __init__(self):
        self._engine = None
        self._lock = threading.Lock()

    def __call__(self, data: bytes) -> dict:
        with self._lock:
            if self._engine is None:
                from .ocr import OCR

                self._engine = OCR()
        return self._engine(data)


def make_server(embed, model_id: str, host: str, port: int, ocr=None) -> ThreadingHTTPServer:
    if host != "localhost" and not ipaddress.ip_address(host).is_loopback:
        raise ValueError("the embedding service binds to loopback only")

    # Bound memory: only this many images are held at once.
    image_slots = threading.BoundedSemaphore(2)

    class Handler(BaseHTTPRequestHandler):
        timeout = 60  # a stalled client must not hold a thread or an image slot

        def log_message(self, *args):
            pass

        def _send(self, status: int, body: dict) -> None:
            data = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def _local(self) -> bool:  # blocks DNS rebinding from a browser
            name = (self.headers.get("Host") or "").rsplit(":", 1)[0].strip("[]")
            return name in ("127.0.0.1", "localhost", "::1") and "Origin" not in self.headers

        def do_GET(self):
            if self.path == "/health" and self._local():
                return self._send(200, {"model": model_id})
            self._send(404, {"error": {"message": "not found"}})

        def _ocr(self):
            kind = (self.headers.get("Content-Type") or "").split(";")[0].strip().lower()
            if kind not in IMAGE_TYPES:
                return self._send(415, {"error": {"message": "image/jpeg or image/png"}})
            try:
                length = int(self.headers.get("Content-Length") or 0)
            except ValueError:
                length = 0
            if not 0 < length <= MAX_IMAGE:
                return self._send(413, {"error": {"message": "body size"}})
            if not image_slots.acquire(timeout=60):
                return self._send(503, {"error": {"message": "busy"}})
            try:
                result = ocr(self.rfile.read(length))
            except BadInput:
                return self._send(400, {"error": {"message": "invalid image"}})
            except FileNotFoundError:
                return self._send(503, {"error": {"message": "OCR models are not installed"}})
            except Exception:
                logging.getLogger("hm_embed").error("OCR failed")
                return self._send(500, {"error": {"message": "inference failed"}})
            finally:
                image_slots.release()
            self._send(200, result)

        def do_POST(self):
            if not self._local():
                return self._send(403, {"error": {"message": "forbidden"}})
            if self.path == "/v1/ocr" and ocr is not None:
                return self._ocr()
            if self.path != "/v1/embeddings":
                return self._send(404, {"error": {"message": "not found"}})
            try:
                length = int(self.headers.get("Content-Length") or 0)
                if not 0 < length <= MAX_BODY:
                    return self._send(413, {"error": {"message": "body size"}})
                body = json.loads(self.rfile.read(length))
                texts = body["input"]
                texts = [texts] if isinstance(texts, str) else texts
                if not (isinstance(texts, list) and 0 < len(texts) <= MAX_INPUTS
                        and all(isinstance(t, str) and t for t in texts)):
                    raise ValueError
                input_type = body.get("input_type")
            except (ValueError, KeyError, TypeError, AttributeError):
                return self._send(400, {"error": {"message": "invalid request"}})
            try:
                vectors = embed(texts, input_type)
            except Exception:
                logging.getLogger("hm_embed").error("inference failed")
                return self._send(500, {"error": {"message": "inference failed"}})
            self._send(200, {
                "object": "list", "model": model_id,
                "data": [{"object": "embedding", "index": i, "embedding": v.tolist()}
                         for i, v in enumerate(vectors)]})

    return ThreadingHTTPServer((host, port), Handler)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="hm-embed-server", description=__doc__)
    ap.add_argument("--host", default=os.environ.get("HM_EMBED_HOST", "127.0.0.1"))
    ap.add_argument("--port", type=int, default=int(os.environ.get("HM_EMBED_PORT", "18091")))
    args = ap.parse_args(argv)
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s %(message)s")
    embedder = Embedder()
    server = make_server(embedder, embedder.model_id, args.host, args.port, ocr=LazyOCR())
    logging.getLogger("hm_embed").info("serving %s", embedder.model_id)
    server.serve_forever()
    return 0
