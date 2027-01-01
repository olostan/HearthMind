import pytest

from hmeval import calibrate
from pairs_from_images import pairs


def data(genuine, impostor, kind="face"):
    return [{"kind": kind, "same": True, "score": s} for s in genuine] + \
           [{"kind": kind, "same": False, "score": s} for s in impostor]


def test_upper_bound_matches_known_values():
    assert calibrate.upper_bound(0, 59) == pytest.approx(0.0495, abs=1e-3)  # rule of three
    assert calibrate.upper_bound(1, 100) == pytest.approx(0.0466, abs=1e-3)
    assert calibrate.upper_bound(5, 5) == 1.0
    assert calibrate.needed_impostors(0.01) == 299 and calibrate.needed_impostors(0.05) == 59


def test_small_samples_are_refused():
    result = calibrate.calibrate(data([0.8] * 30, [0.1] * 58))
    face = result["kinds"]["face"]
    assert face["likely"]["threshold"] is None and face["possible"]["threshold"] is None
    assert "need >= 59" in face["possible"]["refused"]
    assert calibrate.config_yaml(result) == ""
    few_genuine = calibrate.calibrate(data([0.8] * 29, [0.1] * 400))
    assert few_genuine["kinds"]["face"]["likely"]["threshold"] is None


def test_thresholds_meet_the_target_on_the_sample():
    impostor = [i / 1000 for i in range(400)]  # 0.000 .. 0.399
    result = calibrate.calibrate(data([0.5] * 20 + [0.2] * 20, impostor))["kinds"]["face"]
    for level, target in calibrate.TARGETS.items():
        entry = result[level]
        errors = sum(s >= entry["threshold"] for s in impostor)
        assert calibrate.upper_bound(errors, 400) <= target
        # the threshold is the lowest such value
        assert calibrate.upper_bound(errors + 1, 400) > target
    assert result["likely"]["threshold"] > result["possible"]["threshold"]
    assert result["likely"]["true_accept"] == 0.5
    assert result["possible"]["config_key"] == "identity.possible_face"


def test_body_and_pet_share_a_key_and_the_stricter_value_wins():
    result = calibrate.calibrate(
        data([0.9] * 30, [0.2] * 300, "body") + data([0.9] * 30, [0.6] * 300, "pet"))
    assert "likely_body: 0.6001" in calibrate.config_yaml(result)


def test_bad_input_is_rejected():
    with pytest.raises(ValueError):
        calibrate.calibrate([{"kind": "voice", "same": True, "score": 0.1}])
    with pytest.raises(ValueError):
        calibrate.calibrate([{"kind": "face", "same": "yes", "score": 0.1}])


def test_pairs_carry_no_identity_names():
    out = pairs([("alex", [1.0, 0.0]), ("alex", [1.0, 0.0]), ("olha", [0.0, 1.0])], "face")
    assert [p["same"] for p in out] == [True, False, False]
    assert set(out[0]) == {"kind", "same", "score"}
