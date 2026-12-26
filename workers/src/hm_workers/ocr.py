"""Receipt OCR: PP-OCRv5 mobile detector and East Slavic recogniser (uk, ru, be, en).

Recognised text is household content: it is returned to the caller and never logged.
"""

from __future__ import annotations

import struct
import threading

import cv2
import numpy as np
import yaml

from . import models
from .processors.common import BadInput, onnx_session

MAX_PIXELS = 40_000_000
MAX_SIDE = 2560  # receipts are tall; a smaller limit loses small print
MAX_BOXES = 600
REC_HEIGHT, REC_MAX_WIDTH, REC_BATCH = 48, 1600, 8
MEAN = np.array([0.485, 0.456, 0.406], np.float32)
STD = np.array([0.229, 0.224, 0.225], np.float32)


def image_size(data: bytes) -> tuple[int, int]:
    """(width, height) from the JPEG or PNG header, without decoding any pixels."""
    if data[:8] == b"\x89PNG\r\n\x1a\n" and data[12:16] == b"IHDR" and len(data) >= 24:
        return struct.unpack(">II", data[16:24])
    if data[:2] == b"\xff\xd8":
        at = 2
        while at + 9 <= len(data) and data[at] == 0xFF:
            marker = data[at + 1]
            if marker == 0xFF:
                at += 1
                continue
            if 0xD0 <= marker <= 0xD9 or marker == 0x01:
                at += 2
                continue
            if 0xC0 <= marker <= 0xCF and marker not in (0xC4, 0xC8, 0xCC):
                height, width = struct.unpack(">HH", data[at + 5:at + 9])
                return width, height
            at += 2 + struct.unpack(">H", data[at + 2:at + 4])[0]
    raise BadInput("not a JPEG or PNG image")


def decode(data: bytes) -> np.ndarray:
    width, height = image_size(data)  # refuse decompression bombs before decoding
    if not 0 < width * height <= MAX_PIXELS:
        raise BadInput("image dimensions out of range")
    image = cv2.imdecode(np.frombuffer(data, np.uint8), cv2.IMREAD_COLOR)  # applies EXIF
    if image is None:
        raise BadInput("unreadable image")
    return image


def boxes_from_map(prob: np.ndarray, scale_x: float, scale_y: float) -> list[np.ndarray]:
    """DB post-processing: rotated rectangles (4 points, image pixels) of text regions."""
    mask = (prob > 0.3).astype(np.uint8)
    contours, _ = cv2.findContours(mask, cv2.RETR_LIST, cv2.CHAIN_APPROX_SIMPLE)
    found = []
    for contour in contours:
        (cx, cy), (w, h), angle = cv2.minAreaRect(contour)
        if min(w, h) < 3:
            continue
        x, y, bw, bh = cv2.boundingRect(contour)
        inside = np.zeros((bh, bw), np.uint8)
        cv2.fillPoly(inside, [contour - (x, y)], 1)
        if cv2.mean(prob[y:y + bh, x:x + bw], inside)[0] < 0.6:
            continue
        grow = w * h * 1.5 / (2 * (w + h))  # "unclip": the map marks a shrunken region
        points = cv2.boxPoints(((cx, cy), (w + 2 * grow, h + 2 * grow), angle))
        points = points * np.array([scale_x, scale_y], np.float32)
        found.append(points)
    return sorted(found, key=cv2.contourArea, reverse=True)[:MAX_BOXES]


def order_points(points: np.ndarray) -> np.ndarray:
    """top-left, top-right, bottom-right, bottom-left."""
    left, right = np.split(points[np.argsort(points[:, 0])], 2)
    tl, bl = left[np.argsort(left[:, 1])]
    tr, br = right[np.argsort(right[:, 1])]
    return np.array([tl, tr, br, bl], np.float32)


def crop(image: np.ndarray, points: np.ndarray) -> np.ndarray:
    p = order_points(points)
    width = int(max(np.linalg.norm(p[0] - p[1]), np.linalg.norm(p[3] - p[2])))
    height = int(max(np.linalg.norm(p[0] - p[3]), np.linalg.norm(p[1] - p[2])))
    width, height = max(width, 1), max(height, 1)
    target = np.array([[0, 0], [width, 0], [width, height], [0, height]], np.float32)
    out = cv2.warpPerspective(image, cv2.getPerspectiveTransform(p, target), (width, height),
                              flags=cv2.INTER_CUBIC, borderMode=cv2.BORDER_REPLICATE)
    return np.rot90(out) if height >= 1.5 * width else out


def ctc_decode(probs: np.ndarray, characters: list[str]) -> tuple[str, float]:
    """Greedy CTC; class 0 is blank. Confidence is the mean probability of kept characters."""
    best = probs.argmax(1)
    keep = (best != 0) & np.concatenate([[True], best[1:] != best[:-1]])
    if not keep.any():
        return "", 0.0
    text = "".join(characters[i - 1] for i in best[keep])
    return text, float(probs[keep, best[keep]].mean())


def skew(quads: list[np.ndarray]) -> float:
    """Median tilt (radians) of the clearly elongated text boxes."""
    angles = []
    for quad in quads:
        tl, tr, _, bl = order_points(quad)
        top = tr - tl
        if np.linalg.norm(top) > 3 * np.linalg.norm(bl - tl):
            angles.append(float(np.arctan2(top[1], top[0])))
    return float(np.median(angles)) if angles else 0.0


def level(quad: np.ndarray, angle: float) -> tuple:
    """The box of a tilted quad after rotating the page level; used only to group rows."""
    tl, tr, br, bl = order_points(quad)
    centre = (tl + tr + br + bl) / 4
    width = float(np.linalg.norm(tr - tl) + np.linalg.norm(br - bl)) / 2
    height = float(np.linalg.norm(bl - tl) + np.linalg.norm(br - tr)) / 2
    x = float(centre[0] * np.cos(angle) + centre[1] * np.sin(angle))
    y = float(centre[1] * np.cos(angle) - centre[0] * np.sin(angle))
    return x - width / 2, y - height / 2, x + width / 2, y + height / 2


def reading_lines(items: list[tuple]) -> list[tuple[str, float, tuple]]:
    """Join fragments (text, confidence, box, level_box) sharing a row, top to bottom.

    Boxes are (x0, y0, x1, y1). Rows are decided on the level boxes; the returned
    box covers the originals.
    """
    rows: list[list] = []
    for item in sorted(items, key=lambda i: (i[3][1] + i[3][3]) / 2):
        x0, y0, x1, y1 = item[3]
        if rows:
            last = rows[-1][-1][3]
            overlap = min(y1, last[3]) - max(y0, last[1])
            apart = all(min(x1, o[3][2]) - max(x0, o[3][0]) < 0.3 * (x1 - x0) for o in rows[-1])
            if overlap > 0.5 * min(y1 - y0, last[3] - last[1]) and apart:
                rows[-1].append(item)
                continue
        rows.append([item])
    lines = []
    for row in rows:
        row.sort(key=lambda i: i[3][0])
        weights = [len(i[0]) for i in row]
        lines.append((
            " ".join(i[0] for i in row),
            sum(i[1] * w for i, w in zip(row, weights, strict=True)) / sum(weights),
            (min(i[2][0] for i in row), min(i[2][1] for i in row),
             max(i[2][2] for i in row), max(i[2][3] for i in row)),
        ))
    return lines


class OCR:
    def __init__(self):
        det = models.path_of("ocr-det", "inference.onnx")
        rec = models.path_of("ocr-rec-eslav")
        config = yaml.safe_load((rec / "inference.yml").read_text())
        self.detector = onnx_session(det)
        self.recognizer = onnx_session(rec / "inference.onnx")
        self.characters = [str(c) for c in config["PostProcess"]["character_dict"]] + [" "]
        classes = self.recognizer.get_outputs()[0].shape[-1]
        if isinstance(classes, int) and classes != len(self.characters) + 1:
            raise ValueError("recogniser dictionary does not match the model")
        self.model_id = models.ocr_rev()
        self._lock = threading.Lock()

    def detect(self, image: np.ndarray) -> list[np.ndarray]:
        height, width = image.shape[:2]
        scale = min(1.0, MAX_SIDE / max(height, width))
        w = max(32, int(round(width * scale / 32)) * 32)
        h = max(32, int(round(height * scale / 32)) * 32)
        x = (cv2.resize(image, (w, h)).astype(np.float32) / 255 - MEAN) / STD
        prob = self.detector.run(None, {"x": x.transpose(2, 0, 1)[None]})[0][0, 0]
        return boxes_from_map(prob, width / w, height / h)

    def recognize(self, crops: list[np.ndarray]) -> list[tuple[str, float]]:
        out: list = [("", 0.0)] * len(crops)
        by_ratio = sorted(range(len(crops)), key=lambda i: crops[i].shape[1] / crops[i].shape[0])
        for start in range(0, len(by_ratio), REC_BATCH):
            batch = by_ratio[start:start + REC_BATCH]
            widths = [min(REC_MAX_WIDTH, max(8, int(np.ceil(
                REC_HEIGHT * crops[i].shape[1] / crops[i].shape[0])))) for i in batch]
            x = np.zeros((len(batch), 3, REC_HEIGHT, max(320, max(widths))), np.float32)
            for row, (i, w) in enumerate(zip(batch, widths, strict=True)):
                resized = cv2.resize(crops[i], (w, REC_HEIGHT)).astype(np.float32)
                x[row, :, :, :w] = ((resized / 255 - 0.5) / 0.5).transpose(2, 0, 1)
            probs = self.recognizer.run(None, {"x": x})[0]
            for row, i in enumerate(batch):
                out[i] = ctc_decode(probs[row], self.characters)
        return out

    def __call__(self, data: bytes) -> dict:
        image = decode(data)
        height, width = image.shape[:2]
        with self._lock:
            points = self.detect(image)
            texts = self.recognize([crop(image, p) for p in points]) if points else []
        items = []
        angle = skew(points)
        for p, (text, confidence) in zip(points, texts, strict=True):
            if text.strip() and confidence >= 0.5:
                low, high = p.min(axis=0), p.max(axis=0)
                items.append((text.strip(), confidence, (
                    max(0.0, float(low[0])), max(0.0, float(low[1])),
                    min(float(width), float(high[0])), min(float(height), float(high[1]))),
                    level(p, angle)))
        return {"model": self.model_id, "width": width, "height": height, "lines": [
            {"text": text, "confidence": round(min(1.0, c), 3),
             "box": [round(x0 / width, 4), round(y0 / height, 4),
                     round((x1 - x0) / width, 4), round((y1 - y0) / height, 4)]}
            for text, c, (x0, y0, x1, y1) in reading_lines(items)]}
