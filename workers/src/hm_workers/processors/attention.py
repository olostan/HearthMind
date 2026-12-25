"""Deterministic geometry over tracks: interactions and attention windows (perceive@2).

Everything here is a hypothesis from 2-D boxes: "near" means near in the image,
not in the room, and "carrying" means a small object moved inside a person's box.
Distances are in units of image height (x is scaled by the aspect ratio).
"""

from __future__ import annotations

from dataclasses import dataclass
from itertools import combinations

from .detector import iou

MAX_INTERACTIONS = 128
MAX_SEGMENTS = 32
MAX_GAP_MS = 600  # a shorter interruption does not end an interaction
MIN_DURATION_MS = 400
NEAR_GAP = 0.25  # of the smaller box height
MOVED = 0.15  # displacement, in image heights, that counts as movement
CARRIED_MAX_AREA = 0.6  # object area relative to the person's
CARRIABLE = {"object", "package"}
ANIMATE = {"person", "cat", "dog"}
PAD_MS = 400
MAX_SEGMENT_MS = 8000
FAST = 0.15  # image heights per second


@dataclass
class View:
    """One finished track, as the geometry needs it."""

    key: str
    category: str
    boxes: list  # (t_ms, (x, y, w, h), score), ordered by time


def _center(box, aspect):
    x, y, w, h = box
    return (x + w / 2) * aspect, y + h / 2


def _distance(a, b):
    return ((a[0] - b[0]) ** 2 + (a[1] - b[1]) ** 2) ** 0.5


def _gap(a, b, aspect):
    dx = max(0.0, max(a[0], b[0]) - min(a[0] + a[2], b[0] + b[2])) * aspect
    dy = max(0.0, max(a[1], b[1]) - min(a[1] + a[3], b[1] + b[3]))
    return (dx * dx + dy * dy) ** 0.5


def _moved(boxes, aspect) -> float:
    """Largest distance of the centre from where it started."""
    start = _center(boxes[0], aspect)
    return max(_distance(start, _center(b, aspect)) for b in boxes)


def _runs(times: list[int]):
    """Split sorted sample times wherever the gap is too large."""
    run = [times[0]]
    for t in times[1:]:
        if t - run[-1] > MAX_GAP_MS:
            yield run
            run = []
        run.append(t)
    yield run


def _inside(obj, person) -> bool:
    cx, cy = obj[0] + obj[2] / 2, obj[1] + obj[3] / 2
    margin = 0.15 * person[2]
    return (person[0] - margin <= cx <= person[0] + person[2] + margin
            and person[1] <= cy <= person[1] + person[3]
            and obj[2] * obj[3] <= CARRIED_MAX_AREA * person[2] * person[3])


def _carrying(person: View, obj: View, shared: list[int], a: dict, b: dict, aspect: float):
    held = [t for t in shared if _inside(b[t], a[t])]
    if not held:
        return
    for run in _runs(held):
        if run[-1] - run[0] < MIN_DURATION_MS or len(run) < 3:
            continue
        people, things = [a[t] for t in run], [b[t] for t in run]
        travel = _moved(people, aspect)
        # A resting object behind a standing person looks identical: require movement.
        if travel < MOVED or _moved(things, aspect) < 0.6 * travel:
            continue
        offsets = []
        for p, o in zip(people, things, strict=True):
            pc, oc = _center(p, aspect), _center(o, aspect)
            offsets.append(((oc[0] - pc[0]) / p[3], (oc[1] - pc[1]) / p[3]))
        xs, ys = zip(*offsets, strict=True)
        mean = (sum(xs) / len(xs), sum(ys) / len(ys))
        jitter = sum(_distance(o, mean) for o in offsets) / len(offsets)
        if jitter > 0.25:
            continue
        coverage = len(run) / len([t for t in shared if run[0] <= t <= run[-1]])
        confidence = 0.75 * coverage * (1 - 2 * jitter)
        yield {"kind": "carrying", "subject": person.key, "object": obj.key,
               "start_ms": run[0], "end_ms": run[-1], "confidence": round(confidence, 3)}


def interactions(tracks: list[View], aspect: float) -> list[dict]:
    found = []
    for first, second in combinations(tracks, 2):
        # Subject is the person if there is one, otherwise the animal.
        rank = {"person": 0, "cat": 1, "dog": 1}
        s, o = sorted((first, second), key=lambda v: rank.get(v.category, 2))
        a = {t: box for t, box, _ in s.boxes}
        b = {t: box for t, box, _ in o.boxes}
        shared = sorted(a.keys() & b.keys())
        if not shared:
            continue
        carried = []
        if s.category == "person" and o.category in CARRIABLE:
            carried = list(_carrying(s, o, shared, a, b, aspect))
            found += carried
        # Nearness matters for people and animals; vehicle and object pairs are mostly
        # parked things or two detections of one thing.
        if not ({s.category, o.category} & ANIMATE):
            continue
        near = [t for t in shared
                if _gap(a[t], b[t], aspect) <= NEAR_GAP * min(a[t][3], b[t][3])
                and not any(c["start_ms"] <= t <= c["end_ms"] for c in carried)]
        if not near:
            continue
        for run in _runs(near):
            if run[-1] - run[0] < MIN_DURATION_MS:
                continue
            closeness = sum(
                1 - _gap(a[t], b[t], aspect) / (NEAR_GAP * min(a[t][3], b[t][3]) or 1)
                for t in run) / len(run)
            found.append({"kind": "near", "subject": s.key, "object": o.key,
                          "start_ms": run[0], "end_ms": run[-1],
                          "confidence": round(0.4 + 0.35 * max(0.0, closeness), 3)})
    found.sort(key=lambda i: (i["kind"] != "carrying", -i["confidence"],
                              i["start_ms"] - i["end_ms"], i["start_ms"]))
    return sorted(found[:MAX_INTERACTIONS],
                  key=lambda i: (i["start_ms"], i["subject"], i["object"], i["kind"]))


def _windows(tracks: list[View], found: list[dict], times: list[int], aspect: float):
    """Raw (start, end, reason, score) candidates."""
    for i in found:
        yield (i["start_ms"] - PAD_MS, i["end_ms"] + PAD_MS, "interaction",
               0.6 + 0.3 * i["confidence"])
    for t in tracks:
        start, end = t.boxes[0][0], t.boxes[-1][0]
        weight = 1.0 if t.category in ANIMATE else 0.7
        # Present from the first frame is not an arrival; present at the last is not a departure.
        yield (start - PAD_MS, start + PAD_MS, "track_change",
               weight * (0.55 if start > times[0] else 0.3))
        if end < times[-1]:
            yield end - PAD_MS, end + PAD_MS, "track_change", weight * 0.5
        unsure = [ms for ms, _, score in t.boxes if score < 0.5]
        if unsure:
            for run in _runs(unsure):
                if len(run) >= 3:
                    yield run[0] - PAD_MS, run[-1] + PAD_MS, "ambiguity", 0.45
        fast = []
        for (t0, b0, _), (t1, b1, _) in zip(t.boxes, t.boxes[1:], strict=False):
            if t1 > t0:
                speed = _distance(_center(b0, aspect), _center(b1, aspect)) * 1000 / (t1 - t0)
                if speed >= FAST:
                    fast.append((t1, speed))
        if fast:
            speeds = dict(fast)
            for run in _runs([ms for ms, _ in fast]):
                if len(run) >= 2:
                    peak = max(speeds[ms] for ms in run)
                    yield (run[0] - PAD_MS, run[-1] + PAD_MS, "motion",
                           weight * min(0.6, 0.25 + peak / 2))
    # Overlapping same-category tracks are where identities get swapped.
    for a, b in combinations(tracks, 2):
        if a.category != b.category:
            continue
        other = {ms: box for ms, box, _ in b.boxes}
        crossing = [ms for ms, box, _ in a.boxes if ms in other and iou(box, other[ms]) > 0.2]
        if crossing:
            for run in _runs(crossing):
                yield run[0] - PAD_MS, run[-1] + PAD_MS, "ambiguity", 0.65


def segments(tracks: list[View], found: list[dict], times: list[int], aspect: float) -> list[dict]:
    """Merged, bounded attention windows; each keeps the reason of its strongest part."""
    if not times:
        return []
    first, last = times[0], times[-1]
    clipped = sorted(
        (max(first, s), min(last, e), reason, score)
        for s, e, reason, score in _windows(tracks, found, times, aspect))
    merged: list[list] = []
    for s, e, reason, score in clipped:
        if e <= s:
            continue
        current = merged[-1] if merged else None
        if current and s <= current[1] and max(e, current[1]) - current[0] <= MAX_SEGMENT_MS:
            current[1] = max(current[1], e)
            if score > current[3]:
                current[2], current[3] = reason, score
            continue
        if current and s < current[1]:  # full window: the rest starts where it ended
            s = current[1]
            if e <= s:
                continue
        while e - s > MAX_SEGMENT_MS:
            merged.append([s, s + MAX_SEGMENT_MS, reason, score])
            s += MAX_SEGMENT_MS
        merged.append([s, e, reason, score])
    best = sorted(merged, key=lambda m: (-m[3], m[0]))[:MAX_SEGMENTS]
    return [{"start_ms": s, "end_ms": e, "reason": reason, "score": round(score, 3)}
            for s, e, reason, score in sorted(best)]
