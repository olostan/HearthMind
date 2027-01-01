"""Per-clip speaker turns: pyannote segmentation, WeSpeaker embeddings, clustering.

Labels (S1, S2, …) only say "same voice within this clip". Embeddings stay in this
function's memory: they are never returned, stored or compared with anyone.
"""

from __future__ import annotations

import numpy as np
from scipy.cluster.hierarchy import fcluster, linkage

from .. import models
from .common import onnx_session

RATE = 16000
WINDOW = 10 * RATE
HOP = 5 * RATE
FRAME_STEP = 270  # samples between segmentation frames
FRAME_OFFSET = 990
# powerset classes of segmentation-3.0 -> local speakers
POWERSET = ((), (0,), (1,), (2,), (0, 1), (0, 2), (1, 2))
MIN_EMBED = RATE // 2  # shorter speech gives unreliable vectors
CLUSTER_DISTANCE = 0.65  # cosine distance above which voices are different
MAX_SPEAKERS = 8


def mel_filters(bins: int = 80, n_fft: int = 512, low: float = 20.0) -> np.ndarray:
    """Kaldi triangular filters (mel scale 1127 ln(1+f/700), triangles in mel space)."""
    def mel(f):
        return 1127.0 * np.log1p(np.asarray(f) / 700.0)

    edges = np.linspace(mel(low), mel(RATE / 2), bins + 2)
    freqs = mel(np.arange(n_fft // 2 + 1) * RATE / n_fft)
    up = (freqs - edges[:-2, None]) / (edges[1:-1] - edges[:-2])[:, None]
    down = (edges[2:, None] - freqs) / (edges[2:] - edges[1:-1])[:, None]
    return np.maximum(0, np.minimum(up, down)).astype(np.float32)


def fbank(audio: np.ndarray) -> np.ndarray:
    """80-bin Kaldi-style log filterbank, mean-normalised per utterance (WeSpeaker input)."""
    length, shift = 400, 160
    count = 1 + (len(audio) - length) // shift
    frames = np.lib.stride_tricks.sliding_window_view(audio * 32768, length)[::shift][:count]
    frames = frames - frames.mean(axis=1, keepdims=True)
    frames = frames - 0.97 * np.concatenate([frames[:, :1], frames[:, :-1]], axis=1)
    frames = frames * np.hamming(length)
    power = np.abs(np.fft.rfft(frames, 512)) ** 2
    features = np.log(np.maximum(power @ mel_filters().T, np.finfo(np.float32).eps))
    return (features - features.mean(axis=0)).astype(np.float32)


class Diarizer:
    def __init__(self):
        self.segmenter = onnx_session(
            models.path_of("diar-segmentation", "onnx/model.onnx"))
        self.embedder = onnx_session(models.path_of("diar-embedding", "onnx/model.onnx"))

    def frames(self, window: np.ndarray) -> np.ndarray:
        """Boolean [frames, 3] activity of the window's local speakers."""
        padded = np.zeros(WINDOW, np.float32)
        padded[:len(window)] = window
        logits = self.segmenter.run(None, {"input_values": padded[None, None]})[0][0]
        active = np.zeros((len(logits), 3), bool)
        for index, cls in enumerate(logits.argmax(1)):
            active[index, list(POWERSET[cls])] = True
        return active

    def embed(self, audio: np.ndarray) -> np.ndarray:
        vector = self.embedder.run(None, {"input_features": fbank(audio)[None]})[0][0]
        return vector / max(float(np.linalg.norm(vector)), 1e-12)

    def __call__(self, audio: np.ndarray) -> list[tuple[float, float, str]]:
        """Speaker turns as (start_s, end_s, label), labels in order of first appearance."""
        chunks = []  # (embedding, [(start_sample, end_sample)])
        starts = range(0, max(1, len(audio) - WINDOW + HOP), HOP)
        for number, start in enumerate(starts):
            window = audio[start:start + WINDOW]
            active = self.frames(window)
            # Each window decides only its central part, so overlaps do not double count.
            keep_from = 0 if number == 0 else start + (WINDOW - HOP) // 2
            keep_to = len(audio) if number == len(starts) - 1 else start + (WINDOW + HOP) // 2
            for speaker in range(3):
                alone = active[:, speaker] & (active.sum(1) == 1)
                spans = _spans(active[:, speaker], start, len(audio))
                clean = _spans(alone, start, len(audio))
                voice = [audio[a:b] for a, b in clean]
                if sum(map(len, voice)) < MIN_EMBED:
                    continue
                kept = [(max(a, keep_from), min(b, keep_to)) for a, b in spans]
                kept = [(a, b) for a, b in kept if b > a]
                if kept:
                    chunks.append((self.embed(np.concatenate(voice)), kept))
        return turns(chunks)


def _spans(mask: np.ndarray, start: int, total: int) -> list[tuple[int, int]]:
    """Runs of true frames as absolute sample ranges, clipped to the audio."""
    edges = np.flatnonzero(np.diff(np.concatenate([[0], mask.view(np.int8), [0]])))
    spans = []
    for first, last in zip(edges[::2], edges[1::2], strict=True):
        a = start + FRAME_OFFSET // 2 + first * FRAME_STEP
        b = start + FRAME_OFFSET // 2 + last * FRAME_STEP
        if a < total:
            spans.append((int(a), int(min(b, total))))
    return spans


def cluster(vectors: np.ndarray) -> list[int]:
    if len(vectors) < 2:
        return [1] * len(vectors)
    tree = linkage(vectors, method="average", metric="cosine")
    labels = fcluster(tree, CLUSTER_DISTANCE, criterion="distance")
    if labels.max() > MAX_SPEAKERS:
        labels = fcluster(tree, MAX_SPEAKERS, criterion="maxclust")
    return [int(x) for x in labels]


def turns(chunks) -> list[tuple[float, float, str]]:
    if not chunks:
        return []
    ids = cluster(np.stack([vector for vector, _ in chunks]))
    pieces = sorted((a, b, i) for i, (_, spans) in zip(ids, chunks, strict=True) for a, b in spans)
    names: dict[int, str] = {}
    merged: list[list] = []
    for a, b, i in pieces:
        name = names.setdefault(i, f"S{len(names) + 1}")
        previous = next((m for m in reversed(merged) if m[2] == name), None)
        if previous and a - previous[1] <= RATE // 4:
            previous[1] = max(previous[1], b)
        else:
            merged.append([a, b, name])
    return [(a / RATE, b / RATE, name) for a, b, name in merged]


def speaker_at(turns_: list, start: float, end: float) -> str | None:
    """The speaker covering most of [start, end], or None if nobody covers 30 % of it."""
    totals: dict[str, float] = {}
    for a, b, name in turns_:
        overlap = min(end, b) - max(start, a)
        if overlap > 0:
            totals[name] = totals.get(name, 0.0) + overlap
    if not totals:
        return None
    name = max(totals, key=totals.get)
    return name if totals[name] >= 0.3 * max(end - start, 1e-6) else None


def split_by_speaker(words: list[tuple[float, float, str]], turns_: list):
    """Group (start, end, text) words into runs of one speaker: (start, end, text, speaker).

    A single short word assigned differently from both neighbours is treated as noise,
    and a word nobody covers stays with the speaker before it.
    """
    labels = [speaker_at(turns_, a, b) for a, b, _ in words]
    for i in range(1, len(labels)):
        if labels[i] is None:
            labels[i] = labels[i - 1]
    for i in range(1, len(labels) - 1):
        if labels[i - 1] == labels[i + 1] != labels[i] and words[i][1] - words[i][0] < 0.5:
            labels[i] = labels[i - 1]
    groups: list[list] = []
    for (a, b, text), label in zip(words, labels, strict=True):
        if groups and groups[-1][3] == label:
            groups[-1][1] = b
            groups[-1][2] += text
        else:
            groups.append([a, b, text, label])
    return [(a, b, text.strip(), label) for a, b, text, label in groups if text.strip()]
