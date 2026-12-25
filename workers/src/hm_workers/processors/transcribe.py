"""transcribe@1 (English and Ukrainian). The core creates this job only when audio is allowed."""

from __future__ import annotations

import math
import os
from pathlib import Path

import av
import numpy as np

from .. import models
from .common import BadInput, open_video, threads

LANGUAGES = ("en", "uk")
SAMPLE_RATE = 16000

_model = None


def whisper():
    global _model
    if _model is None:
        from faster_whisper import WhisperModel

        device = os.environ.get("HM_DEVICE", "cpu")
        _model = WhisperModel(
            str(models.path_of(models.selected("speech"))), device=device,
            compute_type="int8_float16" if device == "cuda" else "int8",
            cpu_threads=threads(), local_files_only=True)
    return _model


def choose_language(probabilities: dict[str, float]) -> str | None:
    """Prefer the household languages; Ukrainian is often mistaken for a neighbour."""
    if sum(probabilities.get(code, 0.0) for code in LANGUAGES) < 0.2:
        return None
    return max(LANGUAGES, key=lambda code: probabilities.get(code, 0.0))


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


def run(media: Path, params: dict, out: Path) -> dict:
    with open_video(media) as container:
        if not container.streams.audio:
            return {"language": None, "segments": []}
    audio = decode_audio(media)
    if len(audio) < SAMPLE_RATE // 10:
        return {"language": None, "segments": []}
    model = whisper()
    language = params.get("language")
    if language is None:
        _, _, ranked = model.detect_language(audio, vad_filter=True)
        language = choose_language(dict(ranked))
    segments, info = model.transcribe(
        audio, language=language, vad_filter=True, condition_on_previous_text=False,
        beam_size=5)
    found = []
    for s in segments:
        # Typical hallucination on non-speech: high no-speech probability with low likelihood.
        if not s.text.strip() or (s.no_speech_prob > 0.6 and s.avg_logprob < -0.7):
            continue
        found.append({"start_ms": int(s.start * 1000), "end_ms": int(s.end * 1000),
                      "text": s.text.strip(),
                      "confidence": round(min(1.0, math.exp(s.avg_logprob)), 3)})
    spoken = language or (info.language if info.language in LANGUAGES else None)
    return {"language": spoken if found else None, "segments": found}
