import struct
import threading

import cv2
import httpx
import numpy as np
import pytest

from hm_workers import models, ocr
from hm_workers.embed_server import make_server
from hm_workers.processors.common import BadInput


def png(width=8, height=4):
    return cv2.imencode(".png", np.full((height, width, 3), 255, np.uint8))[1].tobytes()


def test_size_is_read_from_headers():
    assert ocr.image_size(png(30, 20)) == (30, 20)
    jpeg = cv2.imencode(".jpg", np.zeros((20, 30, 3), np.uint8))[1].tobytes()
    assert ocr.image_size(jpeg) == (30, 20)
    for bad in (b"GIF89a...", b"", b"\xff\xd8\xff"):
        with pytest.raises(BadInput):
            ocr.image_size(bad)


def test_decompression_bomb_is_refused_before_decoding():
    bomb = b"\x89PNG\r\n\x1a\n" + struct.pack(">I4sII", 13, b"IHDR", 100_000, 100_000)
    with pytest.raises(BadInput, match="dimensions"):
        ocr.decode(bomb)


def test_ctc_decode_collapses_repeats_and_blanks():
    probs = np.eye(3)[[1, 1, 0, 1, 2, 0]]
    assert ocr.ctc_decode(probs, ["а", "б"]) == ("ааб", 1.0)
    assert ocr.ctc_decode(np.eye(3)[[0, 0]], ["а", "б"]) == ("", 0.0)


def test_fragments_on_one_row_become_one_line_in_reading_order():
    items = [(t, c, box, box) for t, c, box in (
        ("42.90", 0.9, (300, 11, 360, 31)), ("ХЛІБ", 0.9, (10, 50, 90, 70)),
        ("МОЛОКО", 0.8, (10, 10, 120, 30)))]
    lines = ocr.reading_lines(items)
    assert [t for t, _, _ in lines] == ["МОЛОКО 42.90", "ХЛІБ"]
    assert lines[0][2] == (10, 10, 360, 31)


def test_tilted_page_is_levelled_before_grouping_rows():
    def quad(x, y, w, angle=0.05):
        c, s = np.cos(angle), np.sin(angle)
        corners = np.array([[x, y], [x + w, y], [x + w, y + 20], [x, y + 20]], np.float32)
        return corners @ np.array([[c, s], [-s, c]], np.float32)

    quads = [quad(0, 100, 150), quad(600, 100, 80), quad(0, 140, 150)]
    angle = ocr.skew(quads)
    assert angle == pytest.approx(0.05, abs=1e-3)
    items = [(t, 0.9, (0, 0, 1, 1), ocr.level(q, angle))
             for t, q in zip(["name", "9.99", "next"], quads, strict=True)]
    assert [line[0] for line in ocr.reading_lines(items)] == ["name 9.99", "next"]


@pytest.fixture
def server():
    def fake(data):
        if data == b"boom":
            raise RuntimeError("x")
        if data == b"missing":
            raise FileNotFoundError("x")
        if data != b"image":
            raise BadInput("bad")
        return {"model": "o@1", "width": 1, "height": 1, "lines": []}

    s = make_server(None, "m", "127.0.0.1", 0, ocr=fake)
    threading.Thread(target=s.serve_forever, daemon=True).start()
    yield f"http://127.0.0.1:{s.server_port}/v1/ocr"
    s.shutdown()


@pytest.mark.parametrize("body,kind,status", [
    (b"image", "image/jpeg", 200), (b"image", "image/png", 200), (b"other", "image/png", 400),
    (b"image", "application/json", 415), (b"", "image/png", 413),
    (b"boom", "image/png", 500), (b"missing", "image/png", 503)])
def test_ocr_endpoint(server, body, kind, status):
    assert httpx.post(server, content=body, headers={"Content-Type": kind}).status_code == status


def test_ocr_endpoint_limits_size_and_origin(server):
    headers = {"Content-Type": "image/png"}
    big = b"0" * (20 * 1024 * 1024 + 1)
    try:
        assert httpx.post(server, content=big, headers=headers).status_code == 413
    except httpx.WriteError:
        pass  # refused and closed before the upload finished
    foreign = {**headers, "Origin": "http://evil"}
    assert httpx.post(server, content=b"image", headers=foreign).status_code == 403


def test_revs_follow_the_contract(capsys):
    assert models.main(["revs"]) == 0
    rows = [line.split("\t") for line in capsys.readouterr().out.splitlines()]
    assert [r[0] for r in rows] == ["probe", "perceive", "identify", "transcribe", "embed", "ocr"]
    assert [r[2] for r in rows[:4]] == ["1", "2", "1", "4"]
    assert all(len(r) == 2 for r in rows[4:])
