"""ComputeCoordinator: `none` (dedicated host) and `resource-leased` (ADR-0009).

A lease here is cooperative scheduling, never fencing: a daemon restart forgets
all leases while holders may keep running.
"""

from __future__ import annotations

import http.client
import json
import socket
import threading
from urllib.parse import urlsplit

# A coordinator may only choose devices, never alter how the child is loaded.
ENV_ALLOWED = ("CUDA_VISIBLE_DEVICES", "CUDA_DEVICE_ORDER", "ROCR_VISIBLE_DEVICES",
               "HIP_VISIBLE_DEVICES", "NVIDIA_VISIBLE_DEVICES")


class ComputeError(Exception):
    pass


class Busy(ComputeError):
    """Someone else holds the resource. A delay, not a failure."""


class Unavailable(ComputeError):
    """Coordinator unreachable, refused or misconfigured: fail closed, no GPU use."""


class Grant:
    def __init__(self, env: dict[str, str] | None = None):
        self.env = env or {}
        self.lost = threading.Event()

    def release(self) -> None:  # pragma: no cover - overridden
        pass

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.release()


class NoneCoordinator:
    """Always grants, but still bounds local GPU concurrency."""

    maps_devices = False

    def __init__(self, capacity: int = 1):
        self._slots = threading.BoundedSemaphore(capacity)

    def acquire(self, resource: str, *, wait_s: float = 0, **_) -> Grant:
        if not self._slots.acquire(timeout=max(wait_s, 0.001)):
            raise Busy("local capacity in use")
        slots = self._slots

        class Local(Grant):
            released = False

            def release(self):
                if not self.released:
                    self.released = True
                    slots.release()

        return Local()


class _UnixConnection(http.client.HTTPConnection):
    def __init__(self, path: str, timeout: float):
        super().__init__("localhost", timeout=timeout)
        self.path = path

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.path)


class _StreamGrant(Grant):
    def __init__(self, env, sock, response):
        super().__init__(env)
        self._sock, self._response = sock, response
        self._releasing = False
        sock.settimeout(None)
        self._thread = threading.Thread(target=self._watch, daemon=True)
        self._thread.start()

    def _watch(self):
        try:
            self._response.readline()  # "released" line or EOF: either way the lease is gone
        except (OSError, http.client.HTTPException, ValueError, AttributeError):
            pass
        if not self._releasing:
            self.lost.set()

    def release(self):
        if self._releasing:
            return
        self._releasing = True
        try:
            self._sock.shutdown(socket.SHUT_RDWR)  # closing the stream releases the lease
        except OSError:
            pass
        self._thread.join(timeout=5)
        self._response.close()
        self._sock.close()


class LeasedCoordinator:
    """Stream-bound leases over the daemon's loopback HTTP API or Unix socket."""

    maps_devices = True

    def __init__(self, url: str, owner: str = "hearthmind"):
        self.url, self.owner = url, owner
        parts = urlsplit(url)
        if parts.scheme not in ("http", "unix"):
            raise Unavailable("coordinator url must be http:// or unix:")
        if parts.scheme == "http" and parts.hostname not in ("127.0.0.1", "localhost", "::1"):
            raise Unavailable("coordinator must be on loopback")
        self._parts = parts

    def _connection(self, timeout: float) -> http.client.HTTPConnection:
        if self._parts.scheme == "unix":
            return _UnixConnection(self._parts.path, timeout)
        return http.client.HTTPConnection(
            self._parts.hostname, self._parts.port or 17420, timeout=timeout)

    def acquire(self, resource: str, *, use: str = "", wait_s: float = 0,
                priority: str = "low", ttl_s: float = 300) -> Grant:
        body = {"resource": resource, "owner": self.owner, "priority": priority,
                "ttl": f"{int(ttl_s)}s", "hold_connection": True, "progress": True}
        if use:
            body["use"] = use
        if wait_s > 0:
            body["wait"] = f"{int(max(wait_s, 1))}s"
        # An unload hook may take up to 60s on top of the queue wait.
        conn = self._connection(timeout=wait_s + 90)
        try:
            conn.request("POST", "/v1/acquire", json.dumps(body),
                         {"Content-Type": "application/json"})
            sock = conn.sock
            response = conn.getresponse()
            while True:
                line = response.readline()
                if not line:
                    raise Unavailable("coordinator closed the stream before granting")
                reply = json.loads(line)
                if reply.get("acquired"):
                    break
                if reply.get("queued"):
                    continue
                error = reply.get("error", f"http {response.status}")
                if error == "busy":
                    raise Busy(f"{resource} busy")
                raise Unavailable(f"coordinator refused: {error}")  # never echo tokens
        except ComputeError:
            conn.close()
            raise
        except (OSError, http.client.HTTPException, ValueError) as exc:
            conn.close()
            raise Unavailable(f"coordinator unreachable: {type(exc).__name__}") from None
        env = {k: str(v) for k, v in (reply.get("env") or {}).items() if k in ENV_ALLOWED}
        return _StreamGrant(env, sock, response)


def make_coordinator(kind: str, url: str = "http://127.0.0.1:17420", owner: str = "hearthmind"):
    if kind == "none":
        return NoneCoordinator()
    if kind == "resource-leased":
        return LeasedCoordinator(url, owner)
    raise ValueError(f"unknown coordinator: {kind}")
