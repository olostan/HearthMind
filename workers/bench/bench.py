"""CPU benchmark, one stage per process: `uv run python bench/bench.py <stage> <data_dir>`.

data_dir holds sample images (*.jpg) and speech/{en_us,uk_ua}.refs.json with WAV files.
No sample data is committed. Prints one JSON object.
"""

import glob
import json
import re
import resource
import sys
import tempfile
import time
from pathlib import Path

import av
import cv2
import numpy as np


def rss_mb():
    return round(resource.getrusage(resource.RUSAGE_SELF).ru_maxrss / 1024)


def timed(f):
    start = time.perf_counter()
    value = f()
    return value, time.perf_counter() - start


def make_video(data: Path, target: Path, seconds=20, fps=15, size=(1280, 720)):
    """Slow pan over sample photos: moving, detectable content without private footage."""
    images = [cv2.imread(str(data / n)) for n in ("img5.jpg", "img3.jpg", "img7.jpg", "img10.jpg")]
    with av.open(str(target), "w") as c:
        v = c.add_stream("libx264", rate=fps)
        v.codec_context.width, v.codec_context.height = size
        v.codec_context.pix_fmt = "yuv420p"
        per = seconds * fps // len(images)
        for image in images:
            big = cv2.resize(image, (int(size[0] * 1.15), int(size[1] * 1.15)))
            for i in range(per):
                dx = int((big.shape[1] - size[0]) * i / per)
                frame = big[50:50 + size[1], dx:dx + size[0]]
                c.mux(v.encode(av.VideoFrame.from_ndarray(frame, format="bgr24")))
        c.mux(v.encode())


def perceive_stage(data: Path):
    from hm_workers.processors import perceive, probe

    with tempfile.TemporaryDirectory() as tmp:
        tmp = Path(tmp)
        make_video(data, tmp / "clip.mp4")
        _, probe_s = timed(lambda: probe.run(tmp / "clip.mp4", {}, tmp))
        _, load_s = timed(perceive.detector)
        result, run_s = timed(lambda: perceive.run(tmp / "clip.mp4", {}, tmp))
    return {"clip": "20 s 1280x720 h264 15 fps, synthetic pan", "probe_s": round(probe_s, 2),
            "model_load_s": round(load_s, 2), "perceive_s": round(run_s, 2),
            "realtime_factor": round(20 / run_s, 1), "sampled_frames_per_s": round(100 / run_s, 1),
            "tracks": [(t["category"], t["start_ms"], t["end_ms"], t["confidence"])
                       for t in result["tracks"]],
            "keyframes": len(result["keyframes"])}


def identify_stage(data: Path):
    from hm_workers.processors.identify import Appearance, Faces

    appearance, a_load = timed(Appearance)
    faces, f_load = timed(Faces)

    def variant(img):  # mirrored, darker, blurred: a weak stand-in for "seen again"
        return cv2.GaussianBlur((cv2.flip(img, 1) * 0.7).astype(np.uint8), (5, 5), 0)

    grid = cv2.imread(str(data / "img6.jpg"))
    h, w = grid.shape[:2]
    dogs = [grid[y:y + h // 2, x:x + w // 2] for y in (0, h // 2) for x in (0, w // 2)]
    vectors, run_s = timed(lambda: [appearance(d) for d in dogs])
    same = [float(v @ appearance(variant(d))) for v, d in zip(vectors, dogs, strict=True)]
    other = [float(vectors[i] @ vectors[j]) for i in range(4) for j in range(i + 1, 4)]

    # faces/<person>_<n>.jpg: two different public-domain photos per person
    face_images = sorted(str(p.relative_to(data)) for p in (data / "faces").glob("*.jpg"))
    found = {}
    face_s = []
    for name in face_images:
        out, seconds = timed(lambda n=name: faces(cv2.imread(str(data / n))))
        face_s.append(seconds)
        if out:
            found[name] = out
    pairs = [(a, b) for i, a in enumerate(found) for b in list(found)[i + 1:]]
    person = lambda n: Path(n).stem.rsplit("_", 1)[0]  # noqa: E731
    face_same = [float(found[a][0] @ found[b][0]) for a, b in pairs if person(a) == person(b)]
    face_other = [float(found[a][0] @ found[b][0]) for a, b in pairs if person(a) != person(b)]
    r = lambda xs: [round(x, 3) for x in xs]  # noqa: E731
    return {"load_s": {"appearance": round(a_load, 2), "faces": round(f_load, 2)},
            "appearance_ms_per_crop": round(run_s / 4 * 1000),
            "face_ms_per_image": round(float(np.mean(face_s[1:])) * 1000),
            "dog_cosine_same_augmented": r(same), "dog_cosine_different": r(other),
            "faces_found": f"{len(found)}/{len(face_images)}",
            "face_cosine_same_person": r(face_same),
            "face_cosine_different": r(face_other)}


def words(text):
    text = text.lower().replace("’", "'").replace("ʼ", "'")
    return re.sub(r"[^\w' ]+", " ", text).split()


def edit_distance(a, b):
    row = list(range(len(b) + 1))
    for i, x in enumerate(a, 1):
        prev, row[0] = row[0], i
        for j, y in enumerate(b, 1):
            prev, row[j] = row[j], min(row[j] + 1, row[j - 1] + 1, prev + (x != y))
    return row[-1]


def speech_stage(data: Path):
    from hm_workers import models
    from hm_workers.processors import transcribe

    _, load_s = timed(transcribe.whisper)
    out = {"model": models.selected("speech"), "model_load_s": round(load_s, 2)}
    for code, expected in (("en_us", "en"), ("uk_ua", "uk")):
        refs = json.loads((data / "speech" / f"{code}.refs.json").read_text())
        errors = total = right_language = 0
        audio_s = run_s = 0.0
        for item in refs:
            path = data / "speech" / item["file"]
            audio_s += len(transcribe.decode_audio(path)) / 16000
            with tempfile.TemporaryDirectory() as tmp:  # processors take a video container
                clip = Path(tmp) / "a.mkv"
                wrap_audio(path, clip)
                result, seconds = timed(lambda c=clip: transcribe.run(c, {}, Path(".")))
            run_s += seconds
            right_language += result["language"] == expected
            ref = words(item["text"])
            errors += edit_distance(ref, words(" ".join(s["text"] for s in result["segments"])))
            total += len(ref)
        out[expected] = {"clips": len(refs), "audio_s": round(audio_s, 1),
                         "seconds": round(run_s, 1), "realtime_factor": round(audio_s / run_s, 2),
                         "wer": round(errors / total, 3), "language_correct": right_language}
    return out


def wrap_audio(wav: Path, target: Path):
    with av.open(str(wav)) as source, av.open(str(target), "w") as c:
        v = c.add_stream("mpeg4", rate=1)
        v.codec_context.width, v.codec_context.height = 64, 64
        v.codec_context.pix_fmt = "yuv420p"
        a = c.add_stream("pcm_s16le", rate=16000)
        a.codec_context.layout = "mono"
        resampler = av.AudioResampler(format="s16", layout="mono", rate=16000)
        c.mux(v.encode(av.VideoFrame.from_ndarray(np.zeros((64, 64, 3), np.uint8), "bgr24")))
        for frame in source.decode(audio=0):
            for chunk in resampler.resample(frame):
                c.mux(a.encode(chunk))
        c.mux(a.encode())
        c.mux(v.encode())


DOCS = [  # synthetic household statements
    "A person carried grocery bags from the car into the kitchen.",
    "Кіт спав на дивані у вітальні.",
    "The delivery driver left a parcel at the front door.",
    "Собака гавкав біля воріт у дворі.",
    "Someone took the bicycle out of the garage.",
    "Ми купили молоко та хліб.",
    "The children left for school in the morning.",
    "Увечері машину припаркували на під'їзній доріжці.",
    "A man watered the plants on the porch.",
    "У нас закінчилася кава.",
]
QUERIES = [
    ("who brought in the shopping", 0), ("where did the cat sleep", 1),
    ("чи приходив кур'єр з посилкою", 2), ("when was the dog barking", 3),
    ("хто взяв велосипед", 4), ("did we buy milk", 5),
    ("коли діти пішли до школи", 6), ("when was the car parked", 7),
    ("хто поливав квіти", 8), ("are we out of coffee", 9),
]


def embed_stage(data: Path):
    from hm_workers.embed_server import Embedder

    embedder, load_s = timed(Embedder)
    docs, doc_s = timed(lambda: embedder(DOCS * 4, "passage"))
    query_s, ranks = [], []
    for text, target in QUERIES:
        q, seconds = timed(lambda t=text: embedder([t], "query"))
        query_s.append(seconds)
        scores = docs[:10] @ q[0]
        ranks.append(int((scores > scores[target]).sum()) + 1)
    return {"model": embedder.model_id, "model_load_s": round(load_s, 2),
            "docs_per_s": round(40 / doc_s, 1),
            "query_ms": round(float(np.median(query_s)) * 1000),
            "dim": int(docs.shape[1]), "top1": sum(r == 1 for r in ranks),
            "mrr": round(float(np.mean([1 / r for r in ranks])), 3), "queries": len(QUERIES)}


if __name__ == "__main__":
    stage, data = sys.argv[1], Path(sys.argv[2])
    stages = {"perceive": perceive_stage, "identify": identify_stage,
              "speech": speech_stage, "embed": embed_stage}
    assert glob.glob(str(data / "*.jpg"))
    result = stages[stage](data)
    result["peak_rss_mb"] = rss_mb()
    print(json.dumps(result, ensure_ascii=False))
