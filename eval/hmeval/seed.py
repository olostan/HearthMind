"""Scripted worker for SYNTHETIC manifests: answers jobs with what the manifest says.

It exercises the core (identity matching, episodes, Ask, search) deterministically
without any model, so the report measures the core's logic, not perception. It uses
the worker protocol to seed and the public API to enrol; never point it at a real
household instance.
"""

from __future__ import annotations

import json
import math
import random
import urllib.error
import urllib.request
from datetime import datetime

from .client import APIError, check_url
from .manifest import Invalid
from .runner import Corpus

DIMENSIONS = 64
DURATION_MS = 8000


def vector(identity: str, similar_to: str | None = None, similarity: float = 0.0) -> list[float]:
    """A stable unit vector per identity; optionally at a chosen cosine to another."""
    def unit(seed: str) -> list[float]:
        rng = random.Random(seed)
        v = [rng.gauss(0, 1) for _ in range(DIMENSIONS)]
        n = math.sqrt(sum(x * x for x in v))
        return [x / n for x in v]

    own = unit(identity)
    if similar_to is None:
        return own
    other = unit(similar_to)
    dot = sum(a * b for a, b in zip(own, other, strict=True))
    ortho = [a - dot * b for a, b in zip(own, other, strict=True)]
    n = math.sqrt(sum(x * x for x in ortho))
    side = math.sqrt(1 - similarity**2)
    return [similarity * b + side * o / n for o, b in zip(ortho, other, strict=True)]


def box(index: int) -> dict:
    """The box position encodes which manifest object a track stands for."""
    return {"t_ms": 0, "x": round(0.02 + 0.08 * index, 4), "y": 0.2, "w": 0.07, "h": 0.5,
            "score": 0.9}


def result(job: dict, clip: dict, version: str, model_rev: str) -> dict:
    processor = job["processor"]
    if processor == "probe":
        return {"duration_ms": DURATION_MS, "width": 640, "height": 360, "video_codec": "h264",
                "audio_codec": None, "fps": 5.0, "has_audio": False, "browser_playable": True,
                "artifacts": []}
    objects = [o for o in clip.get("objects", []) if not o.get("missed")]
    if processor == "perceive":
        out = {"sample_fps": 5.0, "keyframes": [], "artifacts": [], "tracks": [
            {"key": f"t{i + 1}", "category": o["category"], "label": o["category"],
             "start_ms": 0, "end_ms": DURATION_MS, "confidence": 0.9, "boxes": [box(i)]}
            for i, o in enumerate(objects)]}
        if version != "1":
            out["segments"], out["interactions"] = [], []
        return out
    embeddings = []
    for track in job["params"].get("tracks", []):
        index = round((track["boxes"][0]["x"] - 0.02) / 0.08)
        o = objects[index]
        identity = o.get("entity") or f"stranger:{clip['key']}:{index}"
        similar = o.get("similar_to")
        kind = "face" if o["category"] == "person" else "pet"
        embeddings.append({
            "track_id": track["track_id"], "kind": kind, "model": "synthetic",
            "model_rev": model_rev or "synthetic@1", "quality": 0.9,
            "vector": [round(x, 6) for x in vector(
                identity, similar and similar["entity"],
                similar["cosine"] if similar else 0.0)]})
    return {"embeddings": embeddings, "artifacts": []}


class Worker:
    def __init__(self, url: str, token: str):
        self.url, self.token = check_url(url), token
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def post(self, path: str, body: dict):
        request = urllib.request.Request(
            f"{self.url}/internal/v1{path}", data=json.dumps(body).encode(),
            headers={"Authorization": f"Bearer {self.token}",
                     "Content-Type": "application/json"})
        try:
            with self.opener.open(request, timeout=60) as response:
                raw = response.read()
        except urllib.error.HTTPError as exc:
            raise APIError(f"POST {path}: HTTP {exc.code}") from None
        return json.loads(raw) if raw else None


def seed(client, worker, manifest: dict, base: datetime | None, versions: dict[str, str],
         model_revs: dict[str, str]) -> dict:
    if not manifest.get("synthetic"):
        raise Invalid("seeding writes made-up results: only for a manifest with synthetic: true")
    existing = {(e["kind"], e["name"]) for e in client.call("GET", "/entities")["items"]}
    for e in manifest.get("entities", []):
        if (e["kind"], e["name"]) not in existing:
            client.call("POST", "/entities", {"kind": e["kind"], "name": e["name"],
                                              "aliases": e.get("aliases", [])})
    corpus = Corpus(client, manifest, base)
    if len(corpus.assets) != len(manifest["clips"]):
        raise Invalid("not every clip is imported yet (see `hmeval import-commands`)")
    if manifest.get("topology"):
        ids = {c["slug"]: c["id"] for c in client.call("GET", "/cameras")["items"]}
        client.call("PUT", "/topology", {"items": [
            {**edge, "from_camera": ids[edge["from_camera"]], "to_camera": ids[edge["to_camera"]]}
            for edge in manifest["topology"]]})
    clips = {c["key"]: c for c in manifest["clips"]}
    capabilities = [{"name": n, "version": versions[n], "model_rev": model_revs.get(n, "")}
                    for n in ("probe", "perceive", "identify")]
    done: dict[str, int] = {}
    while (reply := worker.post("/jobs/claim", {"processors": capabilities})) is not None:
        job = reply["job"]
        key = corpus.keys.get(job["asset_id"])
        if key is None:
            worker.post(f"/jobs/{job['id']}/release",
                        {"generation": job["generation"], "reason": "not a golden clip"})
            raise Invalid("the instance has recordings outside the synthetic set; use an empty one")
        name = job["processor"]
        worker.post(f"/jobs/{job['id']}/complete", {
            "generation": job["generation"],
            "result": result(job, clips[key], versions[name], model_revs.get(name, ""))})
        done[name] = done.get(name, 0) + 1
    # Enrol through the same correction a person would make.
    enrolled = 0
    for clip in manifest["clips"]:
        if not clip.get("enroll"):
            continue
        tracks = {round((t["boxes"][0]["x"] - 0.02) / 0.08): t
                  for t in corpus.asset(clip["key"])["tracks"]}
        present = [o for o in clip["objects"] if not o.get("missed")]
        for index, o in enumerate(present):
            if o.get("entity") and index in tracks:
                client.call("POST", "/corrections", {
                    "type": "identity", "track_id": tracks[index]["id"],
                    "entity_id": corpus.entities[o["entity"]]})
                enrolled += 1
    return {"jobs": done, "enrolled_tracks": enrolled}
