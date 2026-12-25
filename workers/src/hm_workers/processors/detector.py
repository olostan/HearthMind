"""DETR-family ONNX detector (RF-DETR nano by default, D-FINE as alternative)."""

from __future__ import annotations

import json
from dataclasses import dataclass

import cv2
import numpy as np

from .. import models
from .common import onnx_session

MEAN = np.array([0.485, 0.456, 0.406], np.float32)
STD = np.array([0.229, 0.224, 0.225], np.float32)

PORTABLE = {
    "backpack", "umbrella", "handbag", "suitcase", "sports ball", "bottle", "wine glass", "cup",
    "bowl", "banana", "apple", "sandwich", "orange", "broccoli", "carrot", "pizza", "donut",
    "cake", "laptop", "cell phone", "book", "teddy bear", "skateboard",
}
DIRECT = {"person", "cat", "dog", "bird", "car", "truck", "bicycle", "motorcycle"}
ALIASES = {"motorbike": "motorcycle", "bus": "truck"}


def category(label: str) -> str | None:
    """Contract category, or None for static scene classes we do not track."""
    label = ALIASES.get(label, label)
    if label in DIRECT:
        return label
    return "object" if label in PORTABLE else None


@dataclass
class Detection:
    category: str
    label: str
    score: float
    box: tuple[float, float, float, float]  # normalized x, y, w, h


class Detector:
    def __init__(self, name: str | None = None):
        name = name or models.selected("detector")
        base = models.path_of(name)
        config = json.loads((base / "config.json").read_text())
        pre = json.loads((base / "preprocessor_config.json").read_text())
        self.labels = {int(k): v for k, v in config["id2label"].items()}
        self.size = (pre["size"]["width"], pre["size"]["height"])
        # RF-DETR needs ImageNet normalization although the exported config says
        # do_normalize=false (measured: without it most objects are missed).
        self.normalize = "rfdetr" in name
        self.session = onnx_session(base / "onnx" / "model.onnx")
        self.input = self.session.get_inputs()[0].name

    def __call__(self, image: np.ndarray, threshold: float = 0.35) -> list[Detection]:
        rgb = cv2.cvtColor(cv2.resize(image, self.size), cv2.COLOR_BGR2RGB)
        x = rgb.astype(np.float32) / 255
        if self.normalize:
            x = (x - MEAN) / STD
        logits, boxes = self.session.run(
            ["logits", "pred_boxes"], {self.input: x.transpose(2, 0, 1)[None]})
        probs = 1 / (1 + np.exp(-logits[0]))
        classes, scores = probs.argmax(1), probs.max(1)
        out = []
        for index in np.flatnonzero(scores >= threshold):
            label = self.labels.get(int(classes[index]))
            kind = category(label) if label else None
            if not kind:
                continue
            cx, cy, w, h = (float(v) for v in boxes[0][index])
            x0, y0 = max(0.0, cx - w / 2), max(0.0, cy - h / 2)
            w, h = min(1.0, cx + w / 2) - x0, min(1.0, cy + h / 2) - y0
            if w > 0 and h > 0:
                out.append(Detection(kind, label, float(scores[index]), (x0, y0, w, h)))
        return _suppress(out)


def iou(a, b) -> float:
    ix = max(0.0, min(a[0] + a[2], b[0] + b[2]) - max(a[0], b[0]))
    iy = max(0.0, min(a[1] + a[3], b[1] + b[3]) - max(a[1], b[1]))
    inter = ix * iy
    union = a[2] * a[3] + b[2] * b[3] - inter
    return inter / union if union > 0 else 0.0


def _suppress(detections: list[Detection]) -> list[Detection]:
    """DETR needs no NMS, but near-identical duplicate queries do occur at low thresholds."""
    kept: list[Detection] = []
    for d in sorted(detections, key=lambda d: -d.score):
        if not any(k.category == d.category and iou(k.box, d.box) > 0.8 for k in kept):
            kept.append(d)
    return kept
