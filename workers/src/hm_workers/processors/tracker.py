"""Small ByteTrack-style tracker: constant velocity, two-stage IoU assignment.

Kept local (about 80 lines) because the maintained packages pull large dependency
trees and assume video frame rates; at 5 FPS we want explicit, testable rules.
"""

from __future__ import annotations

import numpy as np
from scipy.optimize import linear_sum_assignment

from .detector import Detection, iou

HIGH, NEW = 0.5, 0.55


class Track:
    def __init__(self, det: Detection, t_ms: int):
        self.category = det.category
        self.labels = [det.label]
        self.boxes = [(t_ms, det.box, det.score)]
        self.velocity = (0.0, 0.0)

    @property
    def last_ms(self) -> int:
        return self.boxes[-1][0]

    def predict(self, t_ms: int):
        t, (x, y, w, h), _ = self.boxes[-1]
        dt = (t_ms - t) / 1000
        return (x + self.velocity[0] * dt, y + self.velocity[1] * dt, w, h)

    def add(self, det: Detection, t_ms: int) -> None:
        t, (x, y, *_), _ = self.boxes[-1]
        dt = (t_ms - t) / 1000
        if dt > 0:
            self.velocity = tuple(
                0.5 * v + 0.5 * (n - o) / dt
                for v, o, n in zip(self.velocity, (x, y), det.box[:2], strict=True))
        self.boxes.append((t_ms, det.box, det.score))
        self.labels.append(det.label)


def _match(tracks, detections, t_ms, minimum):
    if not tracks or not detections:
        return []
    cost = np.ones((len(tracks), len(detections)))
    for i, track in enumerate(tracks):
        predicted = track.predict(t_ms)
        for j, det in enumerate(detections):
            if det.category == track.category:
                cost[i, j] = 1 - iou(predicted, det.box)
    rows, cols = linear_sum_assignment(cost)
    return [(tracks[i], detections[j]) for i, j in zip(rows, cols, strict=True)
            if 1 - cost[i, j] >= minimum]


class Tracker:
    def __init__(self, max_gap_ms: int = 2000, min_hits: int = 2):
        self.max_gap_ms, self.min_hits = max_gap_ms, min_hits
        self.tracks: list[Track] = []

    def update(self, detections: list[Detection], t_ms: int) -> None:
        active = [t for t in self.tracks if t_ms - t.last_ms <= self.max_gap_ms]
        high = [d for d in detections if d.score >= HIGH]
        low = [d for d in detections if d.score < HIGH]
        matched_tracks, matched = set(), set()
        for pool, minimum in ((high, 0.2), (low, 0.4)):
            remaining = [t for t in active if id(t) not in matched_tracks]
            for track, det in _match(remaining, pool, t_ms, minimum):
                track.add(det, t_ms)
                matched_tracks.add(id(track))
                matched.add(id(det))
        self.tracks += [Track(d, t_ms) for d in high if id(d) not in matched and d.score >= NEW]

    def finished(self) -> list[Track]:
        """Tracks seen often enough; a single strong hit is kept (short visibility matters)."""
        return [t for t in self.tracks
                if len(t.boxes) >= self.min_hits or t.boxes[0][2] >= 0.8]
