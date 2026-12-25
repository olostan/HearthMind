"""transcribe@2: English/Ukrainian speech with per-clip speaker turns, and non-speech
sounds. The core creates this job only when audio is allowed."""

from __future__ import annotations

import math
import os
from pathlib import Path

import av
import numpy as np

from .. import models
from . import sounds
from .common import BadInput, open_video, threads
from .speakers import Diarizer, split_by_speaker

LANGUAGES = ("en", "uk")
SAMPLE_RATE = 16000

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


def speech(audio: np.ndarray, language: str | None) -> tuple[str | None, list]:
    """(language, whisper segments that are not obvious hallucinations)."""
    model = whisper()
    if language is None:
        _, _, ranked = model.detect_language(audio, vad_filter=True)
        language = choose_language(dict(ranked))
    segments, info = model.transcribe(
        audio, language=language, vad_filter=True, condition_on_previous_text=False,
        beam_size=5, word_timestamps=True)
    # Typical hallucination on non-speech: high no-speech probability with low likelihood.
    kept = [s for s in segments
            if s.text.strip() and not (s.no_speech_prob > 0.6 and s.avg_logprob < -0.7)]
    spoken = language or (info.language if info.language in LANGUAGES else None)
    return spoken if kept else None, kept


def attribute(segments: list, turns: list) -> list[dict]:
    """Contract segments, split where the speaker changes."""
    out, names = [], {None: None}
    for s in segments:
        words = [(w.start, w.end, w.word) for w in s.words or []] or [(s.start, s.end, s.text)]
        for start, end, text, speaker in split_by_speaker(words, turns):
            # Number the voices that have text: an unheard first voice leaves no gap.
            speaker = names.setdefault(speaker, f"S{len(names)}")
            out.append({"start_ms": int(start * 1000), "end_ms": int(end * 1000), "text": text,
                        "confidence": round(min(1.0, math.exp(s.avg_logprob)), 3),
                        "speaker": speaker})
    return out


def run(media: Path, params: dict, out: Path) -> dict:
    empty = {"language": None, "segments": [], "sounds": []}
    with open_video(media) as container:
        if not container.streams.audio:
            return empty
    audio = decode_audio(media)
    if len(audio) < SAMPLE_RATE // 10:
        return empty
    language, segments = speech(audio, params.get("language"))
    turns = diarizer()(audio) if segments else []
    return {"language": language, "segments": attribute(segments, turns),
            "sounds": sounds.detect(audio, tagger())}
