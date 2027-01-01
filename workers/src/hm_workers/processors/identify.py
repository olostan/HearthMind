"""identify@1: face, body and pet appearance vectors. Never sees a gallery or names."""

from __future__ import annotations

import json
from pathlib import Path

import cv2
import numpy as np

from .. import models
from .common import iter_frames, onnx_session, parse_masks

FRAMES_PER_TRACK = 3
MIN_FACE_PX = 40
MIN_CROP_PX = 32


def normalize(v: np.ndarray) -> np.ndarray:
    norm = float(np.linalg.norm(v))
    return v / norm if norm > 0 else v


class Appearance:
    def __init__(self):
        base = models.path_of("appearance-clip-l")
        pre = json.loads((base / "preprocessor_config.json").read_text())
        self.mean = np.array(pre["image_mean"], np.float32)
        self.std = np.array(pre["image_std"], np.float32)
        self.session = onnx_session(base / "onnx" / "vision_model.onnx")
        self.input = self.session.get_inputs()[0].name
        self.model, self.rev = "appearance-clip-l", models.rev_of("appearance-clip-l")

    def __call__(self, crop: np.ndarray) -> np.ndarray:
        # Letterbox rather than centre crop: heads and feet carry identity.
        h, w = crop.shape[:2]
        side = max(h, w)
        square = np.full((side, side, 3), 114, np.uint8)
        square[(side - h) // 2:(side - h) // 2 + h, (side - w) // 2:(side - w) // 2 + w] = crop
        rgb = cv2.cvtColor(cv2.resize(square, (224, 224), interpolation=cv2.INTER_CUBIC),
                           cv2.COLOR_BGR2RGB)
        x = ((rgb.astype(np.float32) / 255) - self.mean) / self.std
        embedding = self.session.run(None, {self.input: x.transpose(2, 0, 1)[None]})[0]
        return normalize(embedding[0])


class Faces:
    def __init__(self):
        yunet = models.path_of("face-yunet", "face_detection_yunet_2023mar.onnx")
        sface = models.path_of("face-sface", "face_recognition_sface_2021dec.onnx")
        self.detector = cv2.FaceDetectorYN.create(str(yunet), "", (320, 320), 0.8)
        self.recognizer = cv2.FaceRecognizerSF.create(str(sface), "")
        self.model, self.rev = "face-sface", models.rev_of("face-sface")

    def __call__(self, crop: np.ndarray) -> tuple[np.ndarray, float] | None:
        h, w = crop.shape[:2]
        self.detector.setInputSize((w, h))
        _, faces = self.detector.detect(crop)
        if faces is None:
            return None
        face = max(faces, key=lambda f: f[-1] * f[2] * f[3])
        if min(face[2], face[3]) < MIN_FACE_PX:
            return None
        feature = self.recognizer.feature(self.recognizer.alignCrop(crop, face))
        quality = float(face[-1]) * min(1.0, float(min(face[2], face[3])) / 112)
        return normalize(feature[0].copy()), quality


def _crop(image: np.ndarray, box: dict) -> np.ndarray | None:
    h, w = image.shape[:2]
    x0, y0 = max(0, int(box["x"] * w)), max(0, int(box["y"] * h))
    x1 = min(w, int((box["x"] + box["w"]) * w))
    y1 = min(h, int((box["y"] + box["h"]) * h))
    if x1 - x0 < MIN_CROP_PX or y1 - y0 < MIN_CROP_PX:
        return None
    return image[y0:y1, x0:x1]


def _best_boxes(track: dict) -> list[dict]:
    ranked = sorted(track.get("boxes") or [],
                    key=lambda b: -(b.get("score", 0.5) * b["w"] * b["h"]))
    return ranked[:FRAMES_PER_TRACK]


_appearance: Appearance | None = None
_faces: Faces | None = None


def run(media: Path, params: dict, out: Path) -> dict:
    global _appearance, _faces
    masks = parse_masks(params)
    # Biometric kinds are opt-in from the core; absent means none.
    kinds = set(params.get("kinds", ["face", "body", "pet"]))
    wanted: dict[int, list] = {}
    for track in params.get("tracks") or []:
        if track["category"] in ("person", "cat", "dog"):
            for box in _best_boxes(track):
                wanted.setdefault(int(box["t_ms"]), []).append((track, box))
    collected: dict[tuple[str, str], list] = {}
    pending = sorted(wanted)
    if pending:
        for t_ms, image in iter_frames(media, None, masks):
            while pending and t_ms >= pending[0] - 20:
                for track, box in wanted[pending.pop(0)]:
                    crop = _crop(image, box)
                    if crop is None:
                        continue
                    key = track["track_id"]
                    score = float(box.get("score", 0.5))
                    person = track["category"] == "person"
                    if person and "face" in kinds:
                        _faces = _faces or Faces()
                        found = _faces(crop)
                        if found:
                            collected.setdefault((key, "face"), []).append((*found, _faces))
                    body = "body" if person else "pet"
                    if body in kinds:
                        _appearance = _appearance or Appearance()
                        collected.setdefault((key, body), []).append(
                            (_appearance(crop), score, _appearance))
            if not pending:
                break
    embeddings = []
    for (track_id, kind), items in collected.items():
        weights = np.array([q for _, q, _ in items])
        vector = normalize(np.average([v for v, _, _ in items], axis=0, weights=weights))
        embedder = items[0][2]
        embeddings.append({
            "track_id": track_id, "kind": kind, "model": embedder.model,
            "model_rev": embedder.rev, "vector": [round(float(x), 6) for x in vector],
            "quality": round(float(weights.max()), 3),
        })
    return {"embeddings": embeddings, "artifacts": []}
