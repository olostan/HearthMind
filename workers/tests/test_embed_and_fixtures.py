import hashlib
import json
import threading

import httpx
import numpy as np
import pytest
from conftest import FIXTURES, fixture

from hm_workers import models
from hm_workers.embed_server import make_server
from hm_workers.processors import perceive, probe


@pytest.fixture
def server():
    def embed(texts, input_type=None):
        return np.array([[float(len(t)), 1.0] for t in texts])

    s = make_server(embed, "test@1", "127.0.0.1", 0)
    threading.Thread(target=s.serve_forever, daemon=True).start()
    yield f"http://127.0.0.1:{s.server_port}"
    s.shutdown()


def test_embeddings_contract(server):
    r = httpx.post(f"{server}/v1/embeddings", json={"input": ["ab", "abc"], "model": "x"})
    body = r.json()
    assert body["model"] == "test@1"
    assert [d["index"] for d in body["data"]] == [0, 1]
    assert body["data"][1]["embedding"] == [3.0, 1.0]


@pytest.mark.parametrize("payload", [{}, {"input": []}, {"input": [1]}, {"input": [""]}])
def test_embeddings_rejects_bad_input(server, payload):
    assert httpx.post(f"{server}/v1/embeddings", json=payload).status_code == 400


def test_embeddings_refuses_browser_and_foreign_host(server):
    url = f"{server}/v1/embeddings"
    for headers in ({"Origin": "http://evil"}, {"Host": "evil.example"}):
        assert httpx.post(url, json={"input": "a"}, headers=headers).status_code == 403


def test_embeddings_binds_loopback_only():
    with pytest.raises(ValueError):
        make_server(None, "m", "0.0.0.0", 0)


def test_model_verify_detects_corruption(tmp_path, monkeypatch):
    good = b"weights"
    lock = tmp_path / "lock.json"
    lock.write_text(json.dumps({"models": {"m": {"revision": "abc", "files": {
        "f.bin": {"sha256": hashlib.sha256(good).hexdigest(), "size": len(good)}}}}}))
    monkeypatch.setenv("HM_MODEL_LOCK", str(lock))
    assert models.verify("m", tmp_path) == ["f.bin"]
    (tmp_path / "m").mkdir()
    (tmp_path / "m" / "f.bin").write_bytes(good)
    assert models.verify("m", tmp_path) == []
    (tmp_path / "m" / "f.bin").write_bytes(b"WEIGHTS")
    assert models.verify("m", tmp_path) == ["f.bin"]


def test_lock_is_fully_pinned():
    for name, entry in models.load_lock().items():
        assert len(entry["revision"]) == 40 and entry["license"] and entry["files"], name
        assert all(len(f["sha256"]) == 64 and f["size"] > 0 for f in entry["files"].values())


def test_processor_results_match_shared_fixtures(video, tmp_path):
    assert set(probe.run(video, {}, tmp_path)) == set(fixture("result_probe.json"))
    result = perceive.run(video, {}, tmp_path, detect=lambda image: [])
    # schemas/fixtures still shows perceive@1; version 2 adds exactly these two keys.
    assert set(result) == set(fixture("result_perceive.json")) | {"segments", "interactions"}
    assert FIXTURES.is_dir()


def test_model_fetch_resumes_after_a_dropped_connection(tmp_path, monkeypatch):
    good = b"0123456789" * 10
    lock = tmp_path / "lock.json"
    lock.write_text(json.dumps({"models": {"m": {"repo": "o/r", "revision": "abc", "files": {
        "f.bin": {"sha256": hashlib.sha256(good).hexdigest(), "size": len(good)}}}}}))
    monkeypatch.setenv("HM_MODEL_LOCK", str(lock))
    ranges = []

    class Dropping(httpx.SyncByteStream):
        def __iter__(self):
            yield good[:40]
            raise httpx.RemoteProtocolError("peer closed")

    def handler(request):
        ranges.append(request.headers.get("range"))
        if len(ranges) == 1:
            return httpx.Response(200, stream=Dropping())
        start = int(ranges[-1].removeprefix("bytes=").rstrip("-") or 0) if ranges[-1] else 0
        return httpx.Response(206 if start else 200, content=good[start:])

    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        models.fetch("m", client, tmp_path)
    assert (tmp_path / "m" / "f.bin").read_bytes() == good and ranges[0] is None
    assert len(ranges) == 2
