"""Owns one processor subprocess and kills it on cancel, lease loss or timeout."""

from __future__ import annotations

import json
import os
import select
import signal
import subprocess
import sys
import time


class Cancelled(Exception):
    pass


class Crashed(Exception):
    def __init__(self, error_class: str, message: str):
        super().__init__(message)
        self.error_class, self.message = error_class, message


class Unsafe(Exception):
    """The child could not be confirmed dead: stop all further dispatch."""


class Executor:
    def __init__(self, env: dict[str, str] | None = None, command: list[str] | None = None):
        self.env = env or {}
        self.command = command or [sys.executable, "-m", "hm_workers.child"]
        self.process: subprocess.Popen | None = None

    def _start(self) -> None:
        env = {**os.environ, **self.env}
        env.pop("HM_WORKER_TOKEN", None)  # the child needs no core credentials
        env.pop("HM_WORKER_TOKEN_FILE", None)
        stderr = None if env.get("HM_CHILD_STDERR") == "1" else subprocess.DEVNULL
        self.process = subprocess.Popen(
            self.command, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
            stderr=stderr, start_new_session=True)

    def stop(self) -> None:
        process, self.process = self.process, None
        if process is None:
            return
        try:
            os.killpg(process.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        try:
            process.wait(timeout=15)
        except subprocess.TimeoutExpired:
            raise Unsafe("processor child did not exit") from None
        for pipe in (process.stdin, process.stdout):
            try:
                pipe.close()
            except OSError:
                pass

    def run(self, request: dict, cancelled, timeout_s: float = 1800) -> dict:
        """`cancelled()` is polled; returns the processor result."""
        if self.process is None or self.process.poll() is not None:
            self.stop()
            self._start()
        try:
            self.process.stdin.write(json.dumps(request).encode() + b"\n")
            self.process.stdin.flush()
        except OSError:
            self.stop()
            raise Crashed("transient", "processor process unavailable") from None
        deadline, buffer = time.monotonic() + timeout_s, bytearray()
        fd = self.process.stdout.fileno()
        while True:
            if cancelled():
                self.stop()
                raise Cancelled()
            if time.monotonic() > deadline:
                self.stop()
                raise Crashed("resource", "processor timed out")
            if not select.select([fd], [], [], 0.1)[0]:
                continue
            chunk = os.read(fd, 1 << 16)
            if not chunk:
                process = self.process
                self.stop()
                if process.returncode == -signal.SIGKILL:  # usually the OOM killer
                    raise Crashed("resource", "processor killed")
                raise Crashed("bug", f"processor exited {process.returncode}")
            buffer += chunk
            if buffer.endswith(b"\n"):
                reply = json.loads(buffer)
                if "error" in reply:
                    raise Crashed(reply["error"]["class"], reply["error"]["message"])
                return reply["ok"]
