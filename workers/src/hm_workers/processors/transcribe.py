"""transcribe@4: English/Ukrainian speech with per-clip speaker turns, and non-speech
sounds. The core creates this job only when audio is allowed."""

from __future__ import annotations

import math
import ctypes
import importlib.util
import os
from collections import Counter
from pathlib import Path

import av
import numpy as np

from .. import models
from . import sounds
from .common import BadInput, open_video, threads
from .speakers import Diarizer, split_by_speaker

LANGUAGES = ("en", "uk")
SAMPLE_RATE = 16000

MIN_PIECE, MAX_PIECE = int(1.5 * 16000), 28 * 16000
TARGET_PEAK, FLOOR, SPAN = 0.5, 0.004, 8  # SPAN: 0.4 s each side, in 50 ms frames
SURE = 0.9  # of the probability given to the household languages
_model = None
_diarizer = None
_tagger = None


def diarizer() -> Diarizer:
    global _diarizer
    if _diarizer is None:
        _diarizer = Diarizer()
    return _diarizer


def tagger() -> sounds.Tagger:
    global _tagger
    if _tagger is None:
        _tagger = sounds.Tagger()
    return _tagger


def load_cublas() -> None:
    """The speech engine is built for CUDA 12's BLAS. A host that has moved to a newer
    CUDA no longer provides it, so the copy shipped with the worker is loaded by path."""
    spec = importlib.util.find_spec("nvidia")
    for base in (spec.submodule_search_locations or []) if spec else []:
        for name in ("libcublasLt.so.12", "libcublas.so.12"):
            path = Path(base) / "cublas" / "lib" / name
            if path.exists():
                ctypes.CDLL(str(path), mode=ctypes.RTLD_GLOBAL)


def whisper():
    global _model
    if _model is None:
        from faster_whisper import WhisperModel

        device = os.environ.get("HM_DEVICE", "cpu")
        if device == "cuda":
            load_cublas()
        _model = WhisperModel(
            str(models.path_of(models.selected("speech"))), device=device,
            compute_type="int8_float16" if device == "cuda" else "int8",
            cpu_threads=threads(), local_files_only=True)
    return _model


def candidate_languages(probabilities: dict[str, float]) -> list[str]:
    """The household languages worth decoding. Ukrainian, above all when mixed with English,
    is often heard as a neighbouring language, so a stretch of speech is never skipped."""
    ours = sum(probabilities.get(code, 0.0) for code in LANGUAGES)
    best = max(LANGUAGES, key=lambda code: probabilities.get(code, 0.0))
    if ours >= 0.5 and probabilities.get(best, 0.0) >= SURE * ours:
        return [best]
    return list(LANGUAGES)


def decode_audio(media: Path) -> np.ndarray:
    """16 kHz mono float32. faster-whisper 1.2.1's own decoder breaks with PyAV 19."""
    resampler = av.AudioResampler(format="s16", layout="mono", rate=SAMPLE_RATE)
    chunks = []
    try:
        with av.open(str(media)) as container:
            for frame in container.decode(audio=0):
                chunks += [f.to_ndarray().reshape(-1) for f in resampler.resample(frame)]
        chunks += [f.to_ndarray().reshape(-1) for f in resampler.resample(None)]
    except av.FFmpegError as exc:
        raise BadInput(f"unreadable audio: {type(exc).__name__}") from None
    if not chunks:
        return np.zeros(0, np.float32)
    return np.concatenate(chunks).astype(np.float32) / 32768


def pieces(audio: np.ndarray) -> list[tuple[int, int]]:
    """Stretches of speech cut at pauses. Household talk switches between English and
    Ukrainian, and one decoder pass writes one language: it translates or drops the other."""
    from faster_whisper.vad import VadOptions, get_speech_timestamps

    found = get_speech_timestamps(
        audio, VadOptions(min_silence_duration_ms=300, speech_pad_ms=100))
    out: list[list[int]] = []
    for s in found:
        # A very short stretch carries too little to tell the language: join it.
        short = out and (s["end"] - s["start"] < MIN_PIECE
                         or out[-1][1] - out[-1][0] < MIN_PIECE)
        if short and s["end"] - out[-1][0] <= MAX_PIECE:
            out[-1][1] = s["end"]
        else:
            out.append([s["start"], s["end"]])
    return [(a, b) for a, b in out]


def even(audio: np.ndarray) -> np.ndarray:
    """Bring quiet stretches up. A far voice next to a near one, or a quiet recording,
    is otherwise missed by the voice detector and lost."""
    hop = SAMPLE_RATE // 20
    frames = len(audio) // hop + 1
    peaks = np.array([np.abs(audio[i * hop:(i + 1) * hop]).max(initial=0) for i in range(frames)])
    around = np.array([peaks[max(0, i - SPAN):i + SPAN + 1].max() for i in range(frames)])
    # The floor caps the gain, so silence and hiss are not blown up into speech.
    gain = TARGET_PEAK / np.maximum(around, FLOOR)
    window = 2 * SPAN + 1
    gain = np.convolve(np.pad(gain, SPAN, mode="edge"), np.ones(window) / window, "valid")
    gain = np.interp(np.arange(len(audio)), np.arange(frames) * hop, gain)
    return np.clip(audio * gain, -1, 1).astype(np.float32)


def decode(model, audio: np.ndarray, language: str) -> tuple[float, list]:
    """(mean log probability of the words, segments that are not obvious hallucinations)."""
    segments, _ = model.transcribe(
        audio, language=language, condition_on_previous_text=False, beam_size=5,
        word_timestamps=True)
    # Typical hallucination on non-speech: high no-speech probability with low likelihood.
    kept = [s for s in segments
            if s.text.strip() and not (s.no_speech_prob > 0.6 and s.avg_logprob < -0.7)]
    words = [math.log(max(w.probability, 1e-6)) for s in kept for w in s.words or []]
    return (sum(words) / len(words) if words else -math.inf), kept


def speech(audio: np.ndarray, language: str | None) -> list[tuple[float, str, object]]:
    """(offset in seconds, language, whisper segment) for every stretch of speech."""
    model = whisper()
    out = []
    audio = even(audio)
    for start, end in pieces(audio):
        piece = audio[start:end]
        if language:
            candidates = [language]
        else:
            # When the detector is unsure, transcribe both and keep the surer text.
            candidates = candidate_languages(dict(model.detect_language(piece)[2]))
        results = [(*decode(model, piece, code), code) for code in candidates]
        _, segments, code = max(results, key=lambda r: r[0])
        out += [(start / SAMPLE_RATE, code, s) for s in segments]
    return out


def attribute(segments: list, turns: list) -> list[dict]:
    """Contract segments, split where the speaker changes."""
    out, names = [], {None: None}
    for offset, language, s in segments:
        words = [(w.start, w.end, w.word) for w in s.words or []] or [(s.start, s.end, s.text)]
        words = [(offset + a, offset + b, text) for a, b, text in words]
        for start, end, text, speaker in split_by_speaker(words, turns):
            # Number the voices that have text: an unheard first voice leaves no gap.
            speaker = names.setdefault(speaker, f"S{len(names)}")
            out.append({"start_ms": int(start * 1000), "end_ms": int(end * 1000), "text": text,
                        "confidence": round(min(1.0, math.exp(s.avg_logprob)), 3),
                        "speaker": speaker, "language": language})
    return out


def run(media: Path, params: dict, out: Path) -> dict:
    empty = {"language": None, "segments": [], "sounds": []}
    with open_video(media) as container:
        if not container.streams.audio:
            return empty
    audio = decode_audio(media)
    if len(audio) < SAMPLE_RATE // 10:
        return empty
    segments = speech(audio, params.get("language"))
    turns = diarizer()(audio) if segments else []
    spoken = Counter()
    for _, code, s in segments:
        spoken[code] += s.end - s.start
    return {"language": spoken.most_common(1)[0][0] if spoken else None,
            "segments": attribute(segments, turns),
            "sounds": sounds.detect(audio, tagger())}
