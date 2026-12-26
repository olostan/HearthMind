import json
import wave
from pathlib import Path

import av
import numpy as np
import pytest

FIXTURES = Path(__file__).resolve().parents[2] / "schemas" / "fixtures"


def make_video(path, codec="libx264", seconds=2, fps=10, size=(160, 120), audio=False,
               fmt=None, moving=True):
    """Synthetic clip: a white square moving right on grey."""
    w, h = size
    with av.open(str(path), "w", format=fmt) as c:
        v = c.add_stream(codec, rate=fps)
        v.codec_context.width, v.codec_context.height = w, h
        v.codec_context.pix_fmt = "yuv420p"
        a = c.add_stream("aac", rate=48000) if audio else None
        if a:
            a.codec_context.layout = "mono"
        for i in range(seconds * fps):
            img = np.full((h, w, 3), 90, np.uint8)
            x = 10 + (i * 3 if moving else 0)
            img[40:80, x:x + 30] = 255
            c.mux(v.encode(av.VideoFrame.from_ndarray(img, format="rgb24")))
        c.mux(v.encode())
        if a:
            tone = (0.2 * np.sin(np.arange(48000 * seconds) * 440 * 2 * np.pi / 48000))
            for start in range(0, len(tone), 1024):
                f = av.AudioFrame.from_ndarray(
                    tone[start:start + 1024].astype(np.float32)[None], format="fltp",
                    layout="mono")
                f.sample_rate, f.pts = 48000, start
                c.mux(a.encode(f))
            c.mux(a.encode())
    return path


def write_wav(path, samples, rate=16000):
    with wave.open(str(path), "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(rate)
        w.writeframes(samples.astype(np.int16).tobytes())


@pytest.fixture(scope="session")
def video(tmp_path_factory):
    return make_video(tmp_path_factory.mktemp("media") / "clip.mp4")


def fixture(name):
    return json.loads((FIXTURES / name).read_text())
