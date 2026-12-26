"""Speaker turns and sound tags on local samples: `python bench/audio_bench.py sounds|turns <dir>`.

sounds: <dir> holds <label>_<id>.wav clips (label `speech_only` expects no sound label).
turns:  <dir> holds speech/<lang>.json (FLEURS rows with gender) and the WAV files.
No sample data is committed. Prints one JSON object.
"""

import json
import random
import resource
import sys
import time
from pathlib import Path

import numpy as np

from hm_workers.processors import sounds, speakers
from hm_workers.processors.transcribe import decode_audio


def sounds_stage(data: Path) -> dict:
    tagger = sounds.Tagger()
    per_label: dict = {}
    seconds = took = 0.0
    for path in sorted(data.glob("*.wav")):
        label = path.stem.rsplit("_", 1)[0]
        audio = decode_audio(path)
        start = time.perf_counter()
        found = {s["label"] for s in sounds.detect(audio, tagger)}
        took += time.perf_counter() - start
        seconds += len(audio) / 16000
        row = per_label.setdefault(label, {"clips": 0, "hit": 0, "other_labels": []})
        row["clips"] += 1
        row["hit"] += label in found
        row["other_labels"] += sorted(found - {label})
    return {"labels": per_label, "audio_s": round(seconds, 1), "seconds": round(took, 2)}


def turns_stage(data: Path) -> dict:
    """Two-voice clips from a male and a female utterance, one-voice clips from one utterance."""
    voices = {}
    for code in ("en_us", "uk_ua"):
        rows = json.loads((data / "speech" / f"{code}.json").read_text())["rows"][:8]
        for index, row in enumerate(rows):
            voices[(code, index)] = (row["row"]["gender"],
                                     decode_audio(data / "speech" / f"{code}_{index}.wav"))
    diarizer = speakers.Diarizer()
    gap = np.zeros(8000, np.float32)
    rng = random.Random(1)
    males = [k for k, (g, _) in voices.items() if g == 0]
    females = [k for k, (g, _) in voices.items() if g == 1]
    two = []
    for _ in range(12):
        a, b = voices[rng.choice(males)][1], voices[rng.choice(females)][1]
        found = diarizer(np.concatenate([a, gap, b]))
        cut = len(a) / 16000 + 0.25
        first = speakers.speaker_at(found, 0, cut)
        second = speakers.speaker_at(found, cut, cut + len(b) / 16000)
        two.append({"speakers": len({n for *_, n in found}),
                    "separated": first is not None and second is not None and first != second})
    one = [len({n for *_, n in diarizer(audio)}) for _, audio in voices.values()]
    total = sum(len(a) for _, a in voices.values()) / 16000
    start = time.perf_counter()
    diarizer(np.concatenate([a for _, a in voices.values()]))
    return {"two_voice": {"clips": len(two), "separated": sum(t["separated"] for t in two),
                          "exactly_two": sum(t["speakers"] == 2 for t in two)},
            "one_voice": {"clips": len(one), "one_label": one.count(1),
                          "none": one.count(0), "several": sum(n > 1 for n in one)},
            "long_clip": {"audio_s": round(total, 1),
                          "seconds": round(time.perf_counter() - start, 2)}}


if __name__ == "__main__":
    result = {"sounds": sounds_stage, "turns": turns_stage}[sys.argv[1]](Path(sys.argv[2]))
    result["peak_rss_mb"] = round(resource.getrusage(resource.RUSAGE_SELF).ru_maxrss / 1024)
    print(json.dumps(result))
