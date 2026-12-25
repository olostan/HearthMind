import av
import cv2
import numpy as np
import pytest
from conftest import make_video

from hm_workers.processors import identify, perceive, probe, transcribe
from hm_workers.processors.common import BadInput, apply_masks, iter_frames
from hm_workers.processors.detector import Detection, category
from hm_workers.processors.tracker import Tracker

LEFT_HALF = [[[0, 0], [0.5, 0], [0.5, 1], [0, 1]]]


def white_square(image):
    """Deterministic stand-in for the detector: finds the synthetic white square."""
    ys, xs = np.where(image.min(axis=2) > 200)
    if len(xs) < 50:
        return []
    h, w = image.shape[:2]
    box = (xs.min() / w, ys.min() / h, (np.ptp(xs) + 1) / w, (np.ptp(ys) + 1) / h)
    return [Detection("package", "package", 0.9, tuple(float(v) for v in box))]


def test_mask_blacks_out_polygon():
    img = np.full((100, 200, 3), 255, np.uint8)
    apply_masks(img, LEFT_HALF)
    assert img[:, :99].max() == 0 and img[:, 110:].min() == 255


def test_sampling_rate(video):
    times = [t for t, _ in iter_frames(video, 5.0, [])]
    assert times[0] == 0 and len(times) == 10
    assert all(b - a == 200 for a, b in zip(times, times[1:], strict=False))


def test_probe_browser_playable(video, tmp_path):
    result = probe.run(video, {}, tmp_path)
    assert result["browser_playable"] and result["video_codec"] == "h264"
    assert result["duration_ms"] == pytest.approx(2000, abs=150)
    assert [a["name"] for a in result["artifacts"]] == ["thumbnail.jpg"]
    assert (tmp_path / "thumbnail.jpg").stat().st_size > 0


@pytest.mark.parametrize("with_audio", [False, True])
def test_probe_makes_proxy_and_drops_audio_unless_allowed(tmp_path, with_audio):
    src = make_video(tmp_path / "a.mkv", codec="mpeg4", audio=True)
    out = tmp_path / "out"
    out.mkdir()
    result = probe.run(src, {"audio": with_audio}, out)
    assert not result["browser_playable"] and result["has_audio"]
    with av.open(str(out / "proxy.mp4")) as c:
        assert c.streams.video[0].cctx.name == "h264"
        assert len(c.streams.audio) == int(with_audio)


def test_probe_masked_proxy_even_when_playable(video, tmp_path):
    result = probe.run(video, {"masks": LEFT_HALF}, tmp_path)
    assert {a["kind"] for a in result["artifacts"]} == {"thumbnail", "proxy"}
    for _, image in iter_frames(tmp_path / "proxy.mp4", None, []):
        assert image[:, :70].mean() < 8
    assert cv2.imread(str(tmp_path / "thumbnail.jpg"))[:, :70].mean() < 8


def test_invalid_mask_fails_closed(video, tmp_path):
    with pytest.raises(BadInput):
        probe.run(video, {"masks": [[[0, 0], [1, 1]]]}, tmp_path)


def test_corrupt_input(tmp_path):
    (tmp_path / "x.mp4").write_bytes(b"not video" * 100)
    with pytest.raises(BadInput):
        probe.run(tmp_path / "x.mp4", {}, tmp_path)


def test_perceive_tracks_moving_object(video, tmp_path):
    result = perceive.run(video, {}, tmp_path, detect=white_square)
    assert len(result["tracks"]) == 1
    track = result["tracks"][0]
    assert track["start_ms"] == 0 and track["end_ms"] == 1800
    assert track["boxes"][-1]["x"] > track["boxes"][0]["x"]
    reasons = {k["reason"] for k in result["keyframes"]}
    assert {"track_start", "track_end"} <= reasons
    for k in result["keyframes"]:
        assert (tmp_path / k["name"]).is_file()


def test_perceive_masks_before_inference(video, tmp_path):
    seen = []

    def spy(image):
        seen.append(float(image[:, :70].max()))
        return white_square(image)

    perceive.run(video, {"masks": LEFT_HALF}, tmp_path, detect=spy)
    assert seen and max(seen) == 0


def test_tracker_keeps_similar_objects_apart():
    tracker = Tracker()
    for i in range(6):
        tracker.update([
            Detection("dog", "dog", 0.9, (0.1 + i * 0.01, 0.1, 0.1, 0.1)),
            Detection("dog", "dog", 0.9, (0.7 - i * 0.01, 0.6, 0.1, 0.1)),
            Detection("person", "person", 0.9, (0.1 + i * 0.01, 0.1, 0.1, 0.1)),
        ], i * 200)
    assert sorted(t.category for t in tracker.finished()) == ["dog", "dog", "person"]
    assert all(len(t.boxes) == 6 for t in tracker.finished())


def test_static_scene_classes_are_ignored():
    assert category("couch") is None and category("motorbike") == "motorcycle"
    assert category("handbag") == "object"


def test_identify_skips_when_no_kinds_allowed(video, tmp_path):
    params = {"kinds": [], "tracks": [{"track_id": "u", "category": "person",
                                       "boxes": [{"t_ms": 0, "x": 0, "y": 0, "w": 1, "h": 1}]}]}
    assert identify.run(video, params, tmp_path)["embeddings"] == []


def test_transcribe_without_audio_needs_no_model(video, tmp_path):
    assert transcribe.run(video, {}, tmp_path) == {
        "language": None, "segments": [], "sounds": []}


def test_language_choice():
    pick = transcribe.candidate_languages
    assert pick({"en": 0.98, "uk": 0.01}) == ["en"]
    assert pick({"uk": 0.9, "ru": 0.05}) == ["uk"]
    assert pick({"en": 0.5, "uk": 0.4}) == ["en", "uk"]
    # Mixed speech is often heard as a neighbouring language: decode both, never skip.
    assert pick({"ru": 0.6, "uk": 0.3, "en": 0.01}) == ["en", "uk"]
    assert pick({"pl": 0.99, "uk": 0.001}) == ["en", "uk"]


def test_audio_decoding_is_16k_mono(tmp_path):
    src = make_video(tmp_path / "a.mp4", audio=True)
    audio = transcribe.decode_audio(src)
    assert audio.dtype == np.float32 and len(audio) == pytest.approx(32000, rel=0.1)
    assert 0.05 < np.abs(audio).max() <= 1.0


def test_every_lasting_person_gets_a_frame_to_be_shown_in():
    class Track:
        def __init__(self, category, start, end):
            self.category, self.last_ms = category, end
            self.boxes = [(start, (0, 0, 0.1, 0.1), 0.9), (start + 200, (0, 0, 0.5, 0.5), 0.9),
                          (end, (0, 0, 0.1, 0.1), 0.9)]

    tracks = [Track("person", 0, 3000), Track("person", 5000, 9000), Track("person", 100, 300),
              Track("object", 7000, 9999)]
    plan = perceive._picture_frames(tracks, {3000: "track_end"})
    assert plan == {3000: "track_end", 5200: "change"}
