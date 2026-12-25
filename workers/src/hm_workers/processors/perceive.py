"""perceive@1: detect, track and pick keyframes from masked frames."""

from __future__ import annotations

from collections import Counter
from pathlib import Path

from .common import iter_frames, parse_masks, save_jpeg
from .detector import Detector
from .tracker import Tracker

SAMPLE_FPS = 5.0
MAX_KEYFRAMES = 24
INTERVAL_MS = 10_000

_detector: Detector | None = None


def detector() -> Detector:
    global _detector
    if _detector is None:
        _detector = Detector()
    return _detector


def _keyframe_plan(tracks, times: list[int]) -> dict[int, str]:
    """Track starts and ends first, then changes in what is visible, then a coarse interval."""
    plan: dict[int, str] = {}
    for t in tracks:
        plan.setdefault(t.boxes[0][0], "track_start")
    for t in tracks:
        plan.setdefault(t.last_ms, "track_end")
    previous = None
    for ms in times:
        visible = tuple(i for i, t in enumerate(tracks) if t.boxes[0][0] <= ms <= t.last_ms)
        if previous is not None and visible != previous:
            plan.setdefault(ms, "change")
        previous = visible
    next_due = 0
    for ms in times:
        if ms >= next_due:
            plan.setdefault(ms, "interval")
            next_due = ms + INTERVAL_MS
    order = {"track_start": 0, "track_end": 1, "change": 2, "interval": 3}
    keep = sorted(plan.items(), key=lambda kv: (order[kv[1]], kv[0]))[:MAX_KEYFRAMES]
    return dict(sorted(keep))


def run(media: Path, params: dict, out: Path, detect=None) -> dict:
    masks = parse_masks(params)
    fps = float(params.get("sample_fps") or SAMPLE_FPS)
    detect = detect or detector()
    tracker = Tracker()
    times = []
    for t_ms, image in iter_frames(media, fps, masks):
        times.append(t_ms)
        tracker.update(detect(image), t_ms)
    # The core accepts at most 500 tracks per asset: keep the longest-observed ones.
    tracks = sorted(tracker.finished(), key=lambda t: -len(t.boxes))[:500]
    plan = _keyframe_plan(tracks, times)
    keyframes, artifacts = [], []
    if plan:  # second decode keeps memory flat for long clips
        for t_ms, image in iter_frames(media, fps, masks):
            if t_ms in plan:
                name = f"kf_{t_ms:06d}.jpg"
                save_jpeg(out / name, image)
                keyframes.append({"name": name, "t_ms": t_ms, "reason": plan[t_ms]})
                artifacts.append({"name": name, "kind": "keyframe", "t_ms": t_ms})
    result_tracks = []
    for index, t in enumerate(sorted(tracks, key=lambda t: t.boxes[0][0]), 1):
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
            "artifacts": artifacts}
