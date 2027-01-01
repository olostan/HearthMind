"""perceive@3: detect, track, relate tracks and pick keyframes from masked frames."""

from __future__ import annotations

from collections import Counter
from pathlib import Path

from . import attention
from .common import iter_frames, parse_masks, prefetch, save_jpeg
from .detector import Detector
from .tracker import Tracker

SAMPLE_FPS = 5.0
MAX_KEYFRAMES = 24
MAX_PICTURE_FRAMES = 48  # including those added so that each subject can be shown
PICTURE_MIN_MS = 1000  # shorter sightings are mostly detector blips
INTERVAL_MS = 10_000

_detector: Detector | None = None


def detector() -> Detector:
    global _detector
    if _detector is None:
        _detector = Detector()
    return _detector


def _keyframe_plan(tracks, times: list[int], segments=()) -> dict[int, str]:
    """Attention windows first (strongest first), then track starts and ends, changes in
    what is visible and a coarse interval. Returns {t_ms: reason}."""
    edges: dict[int, str] = {}
    for t in tracks:
        edges.setdefault(t.boxes[0][0], "track_start")
    for t in tracks:
        edges.setdefault(t.last_ms, "track_end")
    plan: dict[int, str] = {}
    windows = sorted(segments, key=lambda s: (-s["score"], s["start_ms"]))
    for window in windows:
        inside = [ms for ms in times if window["start_ms"] <= ms <= window["end_ms"]]
        if not inside:
            continue
        middle = (window["start_ms"] + window["end_ms"]) / 2
        edge = [ms for ms in inside if ms in edges]
        ms = min(edge or inside, key=lambda t: abs(t - middle))
        plan.setdefault(ms, edges.get(ms, "change"))
    plan = dict(list(plan.items())[:MAX_KEYFRAMES])
    rest: dict[int, str] = dict(edges)
    previous = None
    for ms in times:
        visible = tuple(i for i, t in enumerate(tracks) if t.boxes[0][0] <= ms <= t.last_ms)
        if previous is not None and visible != previous:
            rest.setdefault(ms, "change")
        previous = visible
    next_due = 0
    for ms in times:
        if ms >= next_due:
            rest.setdefault(ms, "interval")
            next_due = ms + INTERVAL_MS
    order = {"track_start": 0, "track_end": 1, "change": 2, "interval": 3}
    for ms, reason in sorted(rest.items(), key=lambda kv: (order[kv[1]], kv[0])):
        if len(plan) >= MAX_KEYFRAMES:
            break
        plan.setdefault(ms, reason)
    return dict(sorted(plan.items()))


def _picture_frames(tracks, plan: dict[int, str]) -> dict[int, str]:
    """Add a frame for each person or pet that no planned frame shows, at its clearest
    moment, so that somebody can be asked who it is."""
    plan = dict(plan)
    for t in tracks:  # longest observed first
        if len(plan) >= MAX_PICTURE_FRAMES:
            break
        if t.category not in ("person", "cat", "dog") or t.last_ms - t.boxes[0][0] < PICTURE_MIN_MS:
            continue
        if any(ms in plan for ms, _, _ in t.boxes):
            continue
        ms, _, _ = max(t.boxes, key=lambda b: b[1][2] * b[1][3] * b[2])
        plan[ms] = "change"
    return dict(sorted(plan.items()))


def run(media: Path, params: dict, out: Path, detect=None) -> dict:
    masks = parse_masks(params)
    fps = float(params.get("sample_fps") or SAMPLE_FPS)
    detect = detect or detector()
    tracker = Tracker()
    times = []
    aspect = 16 / 9
    for t_ms, image in prefetch(iter_frames(media, fps, masks)):
        times.append(t_ms)
        aspect = image.shape[1] / image.shape[0]
        tracker.update(detect(image), t_ms)
    # The core accepts at most 500 tracks per asset: keep the longest-observed ones.
    tracks = sorted(tracker.finished(), key=lambda t: -len(t.boxes))[:500]
    # Keys are assigned in order of appearance; relations refer to these keys.
    ordered = sorted(tracks, key=lambda t: t.boxes[0][0])
    views = [attention.View(f"t{i}", t.category, t.boxes) for i, t in enumerate(ordered, 1)]
    relations = attention.interactions(views, aspect)
    windows = attention.segments(views, relations, times, aspect)
    plan = _picture_frames(tracks, _keyframe_plan(tracks, times, windows))
    keyframes, artifacts = [], []
    if plan:  # second decode keeps memory flat for long clips
        for t_ms, image in iter_frames(media, fps, masks):
            if t_ms in plan:
                name = f"kf_{t_ms:06d}.jpg"
                save_jpeg(out / name, image)
                keyframes.append({"name": name, "t_ms": t_ms, "reason": plan[t_ms]})
                artifacts.append({"name": name, "kind": "keyframe", "t_ms": t_ms})
            if t_ms >= max(plan):
                break
    result_tracks = []
    for index, t in enumerate(ordered, 1):
        scores = [s for _, _, s in t.boxes]
        result_tracks.append({
            "key": f"t{index}",
            "category": t.category,
            "label": Counter(t.labels).most_common(1)[0][0],
            "start_ms": t.boxes[0][0],
            "end_ms": t.last_ms,
            "confidence": round(sum(scores) / len(scores), 3),
            "boxes": [{"t_ms": ms, "x": round(b[0], 4), "y": round(b[1], 4),
                       "w": round(b[2], 4), "h": round(b[3], 4), "score": round(s, 3)}
                      for ms, b, s in t.boxes],
        })
    return {"sample_fps": fps, "tracks": result_tracks, "keyframes": keyframes,
            "artifacts": artifacts, "segments": windows, "interactions": relations}
