"""Non-speech sounds: CED-tiny AudioSet tagger mapped onto a closed label set."""

from __future__ import annotations

import json

import numpy as np

from .. import models
from .common import onnx_session

RATE = 16000
WINDOW = 2 * RATE
HOP = RATE
SILENCE_RMS = 0.002
MAX_SOUNDS = 64

# Contract label -> AudioSet class names. Anything else is not reported.
CLASSES = {
    "dog_bark": ("Bark", "Yip", "Bow-wow", "Howl"),
    "cat_meow": ("Meow", "Caterwaul"),
    "doorbell": ("Doorbell", "Ding-dong"),
    "knock": ("Knock",),
    "glass_break": ("Shatter",),
    "alarm": ("Alarm", "Alarm clock", "Siren", "Smoke detector", "Fire alarm", "Car alarm"),
    "baby_cry": ("Baby cry",),
    "vehicle": ("Vehicle", "Motor vehicle (road)", "Car", "Car passing by", "Truck",
                "Motorcycle", "Engine"),
    "door": ("Door", "Sliding door", "Slam"),
    "footsteps": ("Walk", "Run"),
    "water": ("Water", "Water tap", "Sink (filling or washing)", "Bathtub (filling or washing)",
              "Toilet flush", "Splash", "Pour"),
}
DEFAULT_THRESHOLD = 0.3
# Broad or frequently confused classes need more evidence.
THRESHOLDS = {"vehicle": 0.4, "water": 0.35}


class Tagger:
    def __init__(self):
        base = models.path_of("audio-ced-tiny")
        labels = json.loads((base / "config.json").read_text())["id2label"]
        index = {name: int(i) for i, name in labels.items()}
        missing = [n for names in CLASSES.values() for n in names if n not in index]
        if missing:
            raise ValueError("tagger labels changed")
        self.columns = {label: [index[n] for n in names] for label, names in CLASSES.items()}
        self.session = onnx_session(base / "model.onnx")

    def __call__(self, audio: np.ndarray) -> np.ndarray:
        """Per-class probabilities of one window (the export already applies the sigmoid)."""
        return self.session.run(None, {"waveform": audio[None]})[0][0]


def detect(audio: np.ndarray, tagger) -> list[dict]:
    """Label intervals at window resolution (1 s hop): no finer timing is claimed."""
    hits: dict[str, list[list]] = {}
    for start in range(0, max(1, len(audio) - HOP), HOP):
        window = audio[start:start + WINDOW]
        if len(window) < RATE // 2 or float(np.sqrt(np.mean(window**2))) < SILENCE_RMS:
            continue
        probabilities = tagger(window)
        end = start + len(window)
        for label, columns in tagger.columns.items():
            score = float(max(probabilities[c] for c in columns))
            if score < THRESHOLDS.get(label, DEFAULT_THRESHOLD):
                continue
            spans = hits.setdefault(label, [])
            if spans and start <= spans[-1][1]:
                spans[-1][1] = end
                spans[-1][2] = max(spans[-1][2], score)
            else:
                spans.append([start, end, score])
    found = [{"start_ms": a * 1000 // RATE, "end_ms": b * 1000 // RATE, "label": label,
              "confidence": round(min(1.0, score), 3)}
             for label, spans in hits.items() for a, b, score in spans]
    best = sorted(found, key=lambda s: -s["confidence"])[:MAX_SOUNDS]
    return sorted(best, key=lambda s: (s["start_ms"], s["label"]))
