from conftest import make_video

from hm_workers.processors import attention, perceive
from hm_workers.processors.attention import View
from hm_workers.processors.detector import Detection

TIMES = list(range(0, 4000, 200))


def view(key, category, box, times=TIMES, score=0.9):
    return View(key, category, [(t, box(t) if callable(box) else box, score) for t in times])


def walking(t, w=0.1, h=0.5):
    return (0.1 + t / 10000, 0.3, w, h)


def bag(t):
    x = 0.1 + t / 10000
    return (x + 0.06, 0.6, 0.04, 0.1)


def test_carried_object_moves_with_the_person():
    found = attention.interactions(
        [view("t1", "object", bag), view("t2", "person", walking)], 16 / 9)
    assert [(i["kind"], i["subject"], i["object"]) for i in found] == [("carrying", "t2", "t1")]
    assert found[0]["start_ms"] == 0 and found[0]["end_ms"] == 3800
    assert 0.4 < found[0]["confidence"] < 0.8  # never certain from 2-D boxes


def test_object_behind_a_standing_person_is_not_carried():
    person = view("t1", "person", (0.1, 0.3, 0.1, 0.5))
    thing = view("t2", "object", (0.13, 0.6, 0.04, 0.1))
    assert [i["kind"] for i in attention.interactions([person, thing], 16 / 9)] == ["near"]


def test_person_walking_past_an_object_does_not_carry_it():
    thing = view("t2", "object", (0.25, 0.6, 0.04, 0.1))
    found = attention.interactions([view("t1", "person", walking), thing], 16 / 9)
    assert not any(i["kind"] == "carrying" for i in found)


def test_near_needs_duration_and_ignores_parked_things():
    a = view("t1", "car", (0.1, 0.5, 0.2, 0.2))
    b = view("t2", "car", (0.31, 0.5, 0.2, 0.2))
    assert attention.interactions([a, b], 16 / 9) == []
    brief = view("t3", "dog", (0.3, 0.5, 0.1, 0.2), times=[0, 200])
    person = view("t4", "person", (0.3, 0.3, 0.1, 0.5))
    assert attention.interactions([person, brief], 16 / 9) == []
    far = view("t5", "dog", (0.8, 0.6, 0.1, 0.1))
    assert attention.interactions([person, far], 16 / 9) == []


def test_segments_are_bounded_ordered_and_inside_the_clip():
    times = list(range(0, 600_000, 200))
    tracks = [view(f"t{i}", "person", (0.1, 0.1, 0.1, 0.3),
                   times=list(range(i * 9000, i * 9000 + 1000, 200))) for i in range(1, 60)]
    found = attention.segments(tracks, [], times, 16 / 9)
    assert len(found) == attention.MAX_SEGMENTS
    for segment in found:
        assert 0 <= segment["start_ms"] < segment["end_ms"] <= times[-1]
        assert segment["end_ms"] - segment["start_ms"] <= attention.MAX_SEGMENT_MS
        assert segment["reason"] in ("track_change", "interaction", "ambiguity", "motion")
        assert 0 <= segment["score"] <= 1
    assert [s["start_ms"] for s in found] == sorted(s["start_ms"] for s in found)


def test_long_activity_is_split_not_dropped():
    found = [{"kind": "near", "subject": "a", "object": "b", "start_ms": 0,
              "end_ms": 20_000, "confidence": 0.5}]
    windows = attention.segments([], found, list(range(0, 20_001, 200)), 1.0)
    assert windows[0]["start_ms"] == 0 and windows[-1]["end_ms"] == 20_000
    assert all(a["end_ms"] == b["start_ms"] for a, b in zip(windows, windows[1:], strict=False))


def test_crossing_same_category_tracks_are_ambiguous():
    a = view("t1", "dog", lambda t: (0.2 + t / 20000, 0.5, 0.15, 0.2))
    b = view("t2", "dog", lambda t: (0.4 - t / 20000, 0.5, 0.15, 0.2))
    assert "ambiguity" in {s["reason"] for s in attention.segments([a, b], [], TIMES, 16 / 9)}


def test_empty_scene():
    assert attention.segments([], [], TIMES, 1.0) == []
    assert attention.segments([], [], [], 1.0) == []


class Track:
    def __init__(self, start, end):
        self.boxes = [(start, None, 0.9)]
        self.last_ms = end


def test_keyframes_come_from_attention_windows_first():
    times = list(range(0, 200_000, 200))
    tracks = [Track(i * 4000, i * 4000 + 1000) for i in range(30)]
    window = {"start_ms": 150_000, "end_ms": 152_000, "reason": "motion", "score": 0.9}
    plan = perceive._keyframe_plan(tracks, times, [window])
    assert len(plan) == perceive.MAX_KEYFRAMES
    assert plan[151_000] == "change"
    assert set(plan.values()) <= {"track_start", "track_end", "change", "interval"}


def test_perceive_reports_carrying_end_to_end(tmp_path):
    clip = make_video(tmp_path / "c.mp4", seconds=3)

    def fake(image):
        import numpy as np

        xs = np.where(image[60].min(axis=1) > 200)[0]
        if not len(xs):
            return []
        x = xs.min() / image.shape[1]
        return [Detection("person", "person", 0.9, (x, 0.2, 0.2, 0.7)),
                Detection("object", "handbag", 0.9, (x + 0.12, 0.55, 0.07, 0.12))]

    result = perceive.run(clip, {}, tmp_path, detect=fake)
    keys = {t["key"] for t in result["tracks"]}
    (relation,) = result["interactions"]
    assert relation["kind"] == "carrying" and {relation["subject"], relation["object"]} == keys
    assert result["segments"][0]["reason"] == "interaction"
    assert result["segments"][-1]["end_ms"] <= 3000
