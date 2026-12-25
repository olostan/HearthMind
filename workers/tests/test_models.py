"""Smoke tests with the real pinned weights; skipped unless HM_MODEL_DIR has them."""

import numpy as np
import pytest

from hm_workers import models
from hm_workers.processors import identify, perceive, transcribe

pytestmark = pytest.mark.models


def need(*names):
    missing = [n for n in names if any(models.verify(n))]
    if missing:
        pytest.skip(f"models not installed: {', '.join(missing)}")


def test_real_detector_runs_and_finds_nothing_in_a_blank_scene(video, tmp_path):
    need("detector-rfdetr-nano")
    result = perceive.run(video, {}, tmp_path)
    assert result["sample_fps"] == 5.0
    assert not any(t["category"] == "person" for t in result["tracks"])


def test_real_identify_returns_unit_vectors(video, tmp_path):
    need("appearance-dinov2-s", "face-yunet", "face-sface")
    params = {"tracks": [{"track_id": "p", "category": "person",
                          "boxes": [{"t_ms": 0, "x": 0, "y": 0, "w": 1, "h": 1, "score": 0.9}]}]}
    result = identify.run(video, params, tmp_path)
    assert [e["kind"] for e in result["embeddings"]] == ["body"]  # no face in a white square
    assert np.linalg.norm(result["embeddings"][0]["vector"]) == pytest.approx(1, abs=1e-3)


def test_real_speech_model_reports_no_speech_for_a_tone(tmp_path):
    need("speech-whisper-small")
    from conftest import make_video

    clip = make_video(tmp_path / "tone.mp4", audio=True)
    result = transcribe.run(clip, {}, tmp_path)
    assert result["segments"] == [] and result["language"] is None
