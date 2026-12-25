import numpy as np

from hm_workers.processors import sounds, speakers, transcribe


def test_fbank_shape_and_mean_normalisation():
    audio = np.random.default_rng(0).normal(0, 0.1, 16000).astype(np.float32)
    features = speakers.fbank(audio)
    assert features.shape == (98, 80) and np.abs(features.mean(axis=0)).max() < 1e-4
    assert speakers.mel_filters().sum(axis=1).min() > 0  # no empty filter


def test_clustering_keeps_voices_apart_and_labels_by_first_appearance():
    a, b = np.eye(4)[0], np.eye(4)[1]
    chunks = [(b, [(0, 16000)]), (a, [(32000, 48000)]), (b, [(64000, 80000)])]
    assert speakers.turns(chunks) == [(0.0, 1.0, "S1"), (2.0, 3.0, "S2"), (4.0, 5.0, "S1")]
    assert speakers.turns([]) == []


def test_speaker_attribution_abstains_without_coverage():
    turns = [(0.0, 2.0, "S1"), (2.0, 4.0, "S2")]
    assert speakers.speaker_at(turns, 0.5, 1.5) == "S1"
    assert speakers.speaker_at(turns, 6.0, 7.0) is None
    assert speakers.speaker_at(turns, 3.9, 9.0) is None


def test_segments_split_at_speaker_change_but_ignore_flicker():
    turns = [(0.0, 2.0, "S1"), (2.0, 4.0, "S2")]
    words = [(0.0, 0.8, " one"), (0.9, 1.8, " two"), (2.1, 3.0, " three"), (3.1, 3.9, " four")]
    assert speakers.split_by_speaker(words, turns) == [
        (0.0, 1.8, "one two", "S1"), (2.1, 3.9, "three four", "S2")]
    flicker = [(0.0, 1.0, "S1"), (1.0, 1.2, "S2"), (1.2, 3.0, "S1")]
    words = [(0.0, 1.0, " a"), (1.0, 1.2, " b"), (1.2, 2.0, " c")]
    assert speakers.split_by_speaker(words, flicker) == [(0.0, 2.0, "a b c", "S1")]
    assert speakers.split_by_speaker(words, []) == [(0.0, 2.0, "a b c", None)]


class FakeTagger:
    columns = {"dog_bark": [0], "knock": [1]}

    def __init__(self):
        self.calls = 0

    def __call__(self, window):
        self.calls += 1
        return np.array([0.9 if self.calls <= 2 else 0.1, 0.29])


def test_sounds_merge_windows_apply_thresholds_and_skip_silence():
    audio = np.full(5 * 16000, 0.1, np.float32)
    assert sounds.detect(audio, FakeTagger()) == [
        {"start_ms": 0, "end_ms": 3000, "label": "dog_bark", "confidence": 0.9}]
    silent = FakeTagger()
    assert sounds.detect(np.zeros(5 * 16000, np.float32), silent) == [] and silent.calls == 0


def test_sound_labels_are_the_contract_set():
    assert set(sounds.CLASSES) == {
        "dog_bark", "cat_meow", "doorbell", "knock", "glass_break", "alarm", "baby_cry",
        "vehicle", "door", "footsteps", "water"}


def test_speaker_field_is_present_and_local():
    class Word:
        def __init__(self, start, end, word):
            self.start, self.end, self.word = start, end, word

    class Segment:
        start, end, text, avg_logprob = 0.0, 1.0, " hi", -0.1
        words = [Word(0.0, 1.0, " hi")]

    # The only voice with text is S1, even if an earlier voice had none.
    assert transcribe.attribute([(0.0, "en", Segment())], [(0.0, 1.0, "S2")])[0]["speaker"] == "S1"
    assert transcribe.attribute([(0.0, "en", Segment())], [])[0]["speaker"] is None


def test_each_stretch_gets_its_own_language(monkeypatch):
    """A clip that switches language is decoded piece by piece."""
    rate = transcribe.SAMPLE_RATE
    spans = [(0, 2 * rate), (3 * rate, 5 * rate), (6 * rate, 8 * rate)]
    detected = iter([{"en": 0.98, "uk": 0.01}, {"uk": 0.97}, {"en": 0.4, "uk": 0.45}])
    decoded = []

    class Word:
        def __init__(self, probability):
            self.start, self.end, self.word, self.probability = 0.0, 1.0, "w", probability

    class Segment:
        def __init__(self, probability):
            self.text, self.start, self.end = "w", 0.0, 1.0
            self.no_speech_prob, self.avg_logprob = 0.0, -0.1
            self.words = [Word(probability)]

    class Model:
        def detect_language(self, audio):
            return None, None, list(next(detected).items())

        def transcribe(self, audio, language, **kwargs):
            decoded.append(language)
            return [Segment({"en": 0.9, "uk": 0.5}[language])], None

    monkeypatch.setattr(transcribe, "whisper", Model)
    monkeypatch.setattr(transcribe, "pieces", lambda audio: spans)
    out = transcribe.speech(np.full(8 * rate, 0.01, np.float32), None)
    # Sure pieces are decoded once; the unsure one twice, keeping the surer text.
    assert decoded == ["en", "uk", "en", "uk"]
    assert [(offset, code) for offset, code, _ in out] == [(0.0, "en"), (3.0, "uk"), (6.0, "en")]


def test_quiet_speech_is_brought_up_without_amplifying_silence():
    tone = np.sin(np.linspace(0, 6000, 48000, dtype=np.float32))
    audio = np.concatenate([tone * 0.8, np.zeros(48000, np.float32), tone * 0.008])
    out = transcribe.even(audio)
    assert out[-24000:].std() > 0.2 and not out[72000:80000].any()
    assert transcribe.even(np.full(16000, 1e-5, np.float32)).max() < 0.01
