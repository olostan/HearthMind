"""Processor subprocess: one JSON request per stdin line, one JSON reply per line.

A separate process so that GPU memory is really freed by exiting and lost leases
can be enforced with SIGKILL. Error messages carry types, never household content.
"""

from __future__ import annotations

import ctypes
import importlib
import json
import os
import signal
import sys
from pathlib import Path

PROCESSORS = ("probe", "perceive", "transcribe", "identify")


def classify(exc: BaseException) -> tuple[str, str]:
    from .processors.common import BadInput, ResourceError

    name = type(exc).__name__
    if isinstance(exc, BadInput):
        return "bad_input", str(exc)
    if isinstance(exc, ResourceError):
        return "resource", str(exc)
    if "cannot be loaded" in str(exc):
        return "resource", "a required system library is missing"
    if isinstance(exc, FileNotFoundError):
        return "resource", "required file or model is missing"
    if isinstance(exc, MemoryError) or "out of memory" in str(exc).lower() \
            or "failed to allocate" in str(exc).lower():
        return "resource", "out of memory"
    # CTranslate2 and ONNX Runtime report GPU trouble as a bare RuntimeError, which
    # is the machine's condition and not a fault in the clip or the code.
    if isinstance(exc, RuntimeError) and "cuda" in str(exc).lower():
        return "resource", "GPU error"
    if isinstance(exc, OSError):
        return "transient", f"{name} errno={exc.errno}"
    return "bug", name


def limit_threads() -> None:
    """OpenCV defaults to a thread per core in every child, and children run side by side."""
    try:
        import cv2

        from .processors.common import threads
    except ImportError:  # a worker without the vision extras
        return
    cv2.setNumThreads(threads())


def main() -> None:
    limit_threads()
    ctypes.CDLL(None).prctl(1, signal.SIGKILL)  # die with the parent (PR_SET_PDEATHSIG)
    protocol = os.fdopen(os.dup(1), "w")
    os.dup2(2, 1)  # library chatter must not corrupt the protocol
    for line in sys.stdin:
        request = json.loads(line)
        try:
            name = request["processor"]
            if name not in PROCESSORS:
                raise ValueError("unknown processor")
            module = importlib.import_module(f"hm_workers.processors.{name}")
            reply = {"ok": module.run(
                Path(request["media"]), request.get("params") or {}, Path(request["out"]))}
        except BaseException as exc:  # report, then let the parent decide
            error_class, message = classify(exc)
            reply = {"error": {"class": error_class, "message": message}}
        protocol.write(json.dumps(reply) + "\n")
        protocol.flush()


if __name__ == "__main__":
    main()
