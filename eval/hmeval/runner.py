"""Score a running hearthd against a golden manifest, through its public API only."""

from __future__ import annotations

from datetime import datetime, timedelta

from . import metrics
from .manifest import clip_start, question_text


class Corpus:
    """Maps manifest keys to the instance's ids."""

    def __init__(self, client, manifest: dict, base: datetime | None):
        self.client, self.manifest, self.base = client, manifest, base
        self.assets: dict[str, str] = {}
        self.entities: dict[str, str] = {}
        cameras = {c["slug"]: c["id"] for c in client.call("GET", "/cameras")["items"]}
        for clip in manifest["clips"]:
            if clip["camera"] not in cameras:
                continue
            start = clip_start(clip, base)
            found = client.call(
                "GET", "/timeline", camera=cameras[clip["camera"]], limit=5,
                **{"from": (start - timedelta(seconds=1)).isoformat(),
                   "to": (start + timedelta(seconds=1)).isoformat()})["items"]
            if len(found) == 1:
                self.assets[clip["key"]] = found[0]["asset_id"]
        names = {(e["kind"], e["name"]): e["id"]
                 for e in client.call("GET", "/entities")["items"]}
        for e in manifest.get("entities", []):
            if (e["kind"], e["name"]) in names:
                self.entities[e["key"]] = names[(e["kind"], e["name"])]
        self.keys = {asset: key for key, asset in self.assets.items()}

    def asset(self, key: str) -> dict:
        return self.client.call("GET", f"/assets/{self.assets[key]}")


def run(client, manifest: dict, base: datetime | None = None, count_possible: bool = False) -> dict:
    corpus = Corpus(client, manifest, base)
    kinds = {e["key"]: e["kind"] for e in manifest.get("entities", [])}
    detected, trials, predicted = [], [], {}
    states: dict[str, int] = {}
    not_scored = 0
    for clip in manifest["clips"]:
        if clip["key"] not in corpus.assets:
            continue
        asset = corpus.asset(clip["key"])
        states[asset["analysis"]] = states.get(asset["analysis"], 0) + 1
        predicted[clip["key"]] = asset.get("episode_id")
        if "objects" not in clip:
            continue
        pairs, extra = metrics.match_tracks(clip["objects"], asset["tracks"])
        detected.append((pairs, extra))
        for wanted, track in pairs:
            # Enrolment clips teach the system the answer; never score identity on them.
            if clip.get("enroll") or "entity" not in wanted:
                continue
            truth = wanted["entity"]
            if track is None or (truth is not None and truth not in corpus.entities):
                not_scored += 1
                continue
            kind = kinds[truth] if truth else \
                ("person" if wanted["category"] == "person" else "pet")
            trials.append((kind, corpus.entities.get(truth),
                           metrics.claimed(track, count_possible)))
    asked = []
    for q in manifest.get("questions", []):
        refs = q.get("support_clips", []) + q.get("expect_clips", [])
        if any(k not in corpus.assets for k in refs):
            continue
        answer = client.call("POST", "/ask", {
            "question": question_text(q, manifest, base), "language": q["language"]})
        for statement in answer.get("statements") or []:
            for evidence in statement.get("evidence") or []:
                evidence["clip"] = corpus.keys.get(evidence["asset_id"])
        allowed = q.get("support_clips", q.get("expect_clips"))
        asked.append({"language": q["language"], "answerable": q["answerable"], "answer": answer,
                      "allowed": None if allowed is None else set(allowed),
                      "expected": set(q.get("expect_clips", [])),
                      "forbidden": q.get("forbidden", [])})
    searches, modes = [], set()
    for s in manifest.get("searches", []):
        if any(k not in corpus.assets for k in s["relevant"]):
            continue
        found = client.call("GET", "/search", q=s["query"], language=s["language"])
        modes.add(found.get("mode"))
        searches.append((s["language"], set(s["relevant"]),
                         [corpus.keys.get(h["clip"]["asset_id"]) for h in found["items"]]))
    golden = [[k for k in group if k in corpus.assets] for group in manifest.get("episodes", [])]
    return {
        "manifest": manifest.get("name"),
        "synthetic": bool(manifest.get("synthetic")),
        "coverage": {
            "clips": len(manifest["clips"]), "clips_found": len(corpus.assets),
            "clips_missing": sorted({c["key"] for c in manifest["clips"]} - set(corpus.assets)),
            "analysis_states": states,
            "questions": [len(asked), len(manifest.get("questions", []))],
            "searches": [len(searches), len(manifest.get("searches", []))],
        },
        "detection": metrics.detection(detected),
        "identity": {"count_possible": count_possible, "not_scored": not_scored,
                     "classes": metrics.identity(trials)},
        "episodes": metrics.episodes([g for g in golden if g], predicted),
        "ask": metrics.ask(asked),
        "search": {"modes": sorted(m for m in modes if m), **metrics.recall_at_k(searches)},
    }
