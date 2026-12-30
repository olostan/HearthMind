"""Shared decoding, masking and runtime helpers. Masks apply before anything sees pixels."""

from __future__ import annotations

import os
import queue
import threading
from pathlib import Path

import av
import cv2
import numpy as np


class BadInput(Exception):
    pass


class ResourceError(Exception):
    pass


def threads() -> int:
    return int(os.environ.get("HM_THREADS") or min(8, os.cpu_count() or 4))


def onnx_session(path: Path):
    import onnxruntime as ort

    options = ort.SessionOptions()
    options.intra_op_num_threads = threads()
    # Idle pool threads that spin take cores from the jobs running beside this one.
    options.add_session_config_entry("session.intra_op.allow_spinning", "0")
    options.log_severity_level = 3  # errors only: exported graphs carry unused initializers
    providers = ["CPUExecutionProvider"]
    if os.environ.get("HM_DEVICE") == "cuda":
        # Never fall back silently: the caller holds a GPU lease for this.
        if "CUDAExecutionProvider" not in ort.get_available_providers():
            raise ResourceError("CUDA execution provider is not installed")
        ort.preload_dlls()  # CUDA libraries installed as Python wheels
        providers = ["CUDAExecutionProvider"]
    session = ort.InferenceSession(str(path), options, providers=providers)
    # ONNX Runtime quietly uses the CPU if CUDA cannot start (missing library, no memory).
    if providers[0] == "CUDAExecutionProvider" and session.get_providers()[0] != providers[0]:
        raise ResourceError("CUDA execution provider could not start")
    return session


def apply_masks(image: np.ndarray, masks: list) -> np.ndarray:
    """Black out normalized polygons, in place."""
    if not masks:
        return image
    height, width = image.shape[:2]
    polygons = [
        np.array([[round(x * width), round(y * height)] for x, y in polygon], np.int32)
        for polygon in masks
    ]
    cv2.fillPoly(image, polygons, (0, 0, 0))
    return image


def parse_masks(params: dict) -> list:
    masks = params.get("masks") or []
    for polygon in masks:  # an invalid mask must fail the job, never be ignored
        if len(polygon) < 3 or any(len(p) != 2 for p in polygon):
            raise BadInput("invalid mask polygon")
    return masks


def open_video(path: Path):
    try:
        container = av.open(str(path))
    except av.FFmpegError as exc:
        raise BadInput(f"unreadable media: {type(exc).__name__}") from None
    if not container.streams.video:
        container.close()
        raise BadInput("no video stream")
    codec = container.streams.video[0].codec_context
    codec.thread_type = "AUTO"
    codec.thread_count = threads()  # libav would otherwise start one per core in every job
    return container


def iter_frames(path: Path, sample_fps: float | None, masks: list):
    """Yield (t_ms, masked BGR image), t_ms relative to the first frame."""
    with open_video(path) as container:
        stream = container.streams.video[0]
        first, next_due = None, 0.0
        index = 0
        rate = float(stream.average_rate or 25)
        try:
            for frame in container.decode(stream):
                t = frame.time if frame.time is not None else index / rate
                index += 1
                first = t if first is None else first
                ms = (t - first) * 1000
                if sample_fps:
                    if ms + 1e-6 < next_due:
                        continue
                    next_due = max(next_due + 1000 / sample_fps, ms)
                yield int(round(ms)), apply_masks(frame.to_ndarray(format="bgr24"), masks)
        except av.FFmpegError as exc:
            raise BadInput(f"corrupt media: {type(exc).__name__}") from None


def prefetch(items, size: int = 4):
    """Produce items on another thread, so that decoding goes on while a model runs."""
    queued: queue.Queue = queue.Queue(maxsize=size)
    stop = threading.Event()
    end = object()

    def put(entry) -> bool:
        while not stop.is_set():
            try:
                queued.put(entry, timeout=0.1)
                return True
            except queue.Full:
                pass
        return False

    def produce() -> None:
        try:
            for item in items:
                if not put((item, None)):
                    return
            put((end, None))
        except BaseException as exc:  # raised again by the consumer
            put((end, exc))
        finally:
            close = getattr(items, "close", None)
            if close:
                close()

    thread = threading.Thread(target=produce, daemon=True)
    thread.start()
    try:
        while True:
            item, error = queued.get()
            if error is not None:
                raise error
            if item is end:
                return
            yield item
    finally:
        stop.set()
        thread.join()


def save_jpeg(path: Path, image: np.ndarray, max_width: int = 1280) -> None:
    height, width = image.shape[:2]
    if width > max_width:
        image = cv2.resize(image, (max_width, round(height * max_width / width)),
                           interpolation=cv2.INTER_AREA)
    if not cv2.imwrite(str(path), image, [cv2.IMWRITE_JPEG_QUALITY, 85]):
        raise ResourceError("cannot write artifact")
