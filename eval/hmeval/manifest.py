"""Golden manifest: what is true about a corpus. Format described in ../README.md."""

from __future__ import annotations

import json
import re
from datetime import datetime, timedelta
from pathlib import Path

CATEGORIES = ("person", "cat", "dog", "bird", "car", "truck", "bicycle", "motorcycle", "package",
              "object")
ENTITY_KINDS = ("person", "pet", "visitor")
DATE = re.compile(r"\{date:([A-Za-z0-9_-]+)\}")


class Invalid(ValueError):
    pass


def _need(condition, message: str) -> None:
    if not condition:
        raise Invalid(message)


def _unique(items: list, what: str) -> dict:
    keys = [i.get("key", i.get("id")) for i in items]
    _need(all(keys) and len(set(keys)) == len(keys), f"{what}: keys must be present and unique")
    return dict(zip(keys, items, strict=True))


def validate(data: dict) -> dict:
    """Check references and vocabulary; a silent typo would silently change a metric."""
    _need(data.get("schema") == 1, "schema must be 1")
    entities = _unique(data.get("entities", []), "entities")
    for e in entities.values():
        _need(e.get("kind") in ENTITY_KINDS and e.get("name"), f"entity {e['key']}: kind and name")
    cameras = {c["slug"] for c in data.get("cameras", [])}
    for edge in data.get("topology", []):
        ends = {edge.get("from_camera"), edge.get("to_camera")}
        _need(ends <= cameras, "topology: unknown camera")
    clips = _unique(data.get("clips", []), "clips")
    for key, clip in clips.items():
        _need(clip.get("camera") in cameras, f"clip {key}: unknown camera")
        _need(("start" in clip) != ("offset_s" in clip),
              f"clip {key}: exactly one of start/offset_s")
        for o in clip.get("objects", []):
            _need(o.get("category") in CATEGORIES, f"clip {key}: bad category")
            entity = o.get("entity")
            if entity is not None:
                _need(entity in entities, f"clip {key}: unknown entity {entity}")
                animal = o["category"] in ("cat", "dog")
                _need((entities[entity]["kind"] == "pet") == animal
                      and (animal or o["category"] == "person"),
                      f"clip {key}: entity {entity} cannot be a {o['category']}")
    seen: list[str] = []
    for group in data.get("episodes", []):
        _need(all(k in clips for k in group), "episodes: unknown clip")
        seen += group
    _need(len(seen) == len(set(seen)), "episodes: a clip is in two episodes")
    for q in _unique(data.get("questions", []), "questions").values():
        _need(q.get("language") in ("en", "uk") and q.get("question"),
              f"question {q['id']}: language en|uk and text")
        _need(isinstance(q.get("answerable"), bool), f"question {q['id']}: answerable true|false")
        refs = q.get("support_clips", []) + q.get("expect_clips", []) + DATE.findall(q["question"])
        _need(all(k in clips for k in refs), f"question {q['id']}: unknown clip")
    for s in data.get("searches", []):
        _need(s.get("query") and s.get("relevant") and all(k in clips for k in s["relevant"]),
              "searches: query and relevant clips required")
        _need(s.get("language") in ("en", "uk"), "searches: language en|uk")
    return data


def load(path: Path) -> dict:
    return validate(json.loads(Path(path).read_text(encoding="utf-8")))


def clip_start(clip: dict, base: datetime | None) -> datetime:
    """Absolute start of a clip; relative clips need the base time used at import."""
    if "start" in clip:
        value = datetime.fromisoformat(clip["start"])
    else:
        _need(base is not None, "this manifest uses offset_s: pass --base (the import base time)")
        value = base + timedelta(seconds=clip["offset_s"])
    _need(value.tzinfo is not None, "clip times need an offset")
    return value.replace(microsecond=0)


def question_text(question: dict, manifest: dict, base: datetime | None) -> str:
    """Fill {date:clipkey} with the clip's local date, so questions stay valid over time."""
    clips = {c["key"]: c for c in manifest["clips"]}
    return DATE.sub(lambda m: clip_start(clips[m[1]], base).date().isoformat(),
                    question["question"])
