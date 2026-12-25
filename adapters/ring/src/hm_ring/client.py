"""Narrow interface over ring-doorbell so tests never touch the real service."""

from __future__ import annotations

import json
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import Protocol

from .fsutil import write_json

USER_AGENT = "HearthMind/0.1"


class ProviderError(Exception):
    """Transient provider failure."""


class AuthRequired(ProviderError):
    """Credentials missing, revoked or 2FA needed; an operator must run `hm-ring login`."""


class NotAvailable(ProviderError):
    """The provider has no downloadable recording for this event (now)."""


@dataclass(frozen=True)
class Event:
    event_id: str
    created_at: datetime
    kind: str
    duration_ms: int | None
    recording_ready: bool = True


@dataclass(frozen=True)
class Camera:
    ref: str
    name: str
    has_subscription: bool


class Client(Protocol):
    async def cameras(self) -> list[Camera]: ...
    async def history(self, ref: str, limit: int, older_than: str | None) -> list[Event]: ...
    async def download(self, ref: str, event_id: str) -> bytes: ...
    async def close(self) -> None: ...


def save_token(path: Path, token: dict) -> None:
    write_json(path, token, mode=0o600)


def _translate(exc: Exception) -> ProviderError:
    from ring_doorbell import exceptions as rex

    if isinstance(exc, rex.AuthenticationError | rex.Requires2FAError):
        return AuthRequired("authentication")
    status = getattr(exc.__cause__, "status", None)
    if status in (401, 403):
        return AuthRequired("authentication")
    if status in (404, 410):
        return NotAvailable("not found")
    # Library messages may embed URLs with identifiers; keep only the type and status.
    return ProviderError(f"{type(exc).__name__} status={status}")


class RingClient:
    """ring-doorbell 0.11 adapter."""

    def __init__(self, token_path: Path, hardware_id: str):
        from ring_doorbell import Auth, Ring

        if not token_path.is_file():
            raise AuthRequired("no token")
        self._auth = Auth(
            USER_AGENT,
            json.loads(token_path.read_text()),
            lambda t: save_token(token_path, t),
            hardware_id=hardware_id,
        )
        self._ring = Ring(self._auth)
        self._devices: dict[str, object] = {}

    async def cameras(self) -> list[Camera]:
        from ring_doorbell import exceptions as rex

        try:
            await self._ring.async_update_data()
        except rex.RingError as exc:
            raise _translate(exc) from None
        self._devices = {str(d.id): d for d in self._ring.video_devices()}
        return [Camera(ref, d.name, d.has_subscription) for ref, d in self._devices.items()]

    async def _device(self, ref: str):
        if ref not in self._devices:
            await self.cameras()
        if ref not in self._devices:
            raise NotAvailable("unknown camera")
        return self._devices[ref]

    async def history(self, ref, limit, older_than):
        from ring_doorbell import exceptions as rex

        device = await self._device(ref)
        try:
            rows = await device.async_history(
                limit=limit, older_than=int(older_than) if older_than else None
            )
        except rex.RingError as exc:
            raise _translate(exc) from None
        out = []
        for row in rows:
            duration = row.get("duration")
            status = (row.get("recording") or {}).get("status")
            out.append(
                Event(
                    event_id=str(row["id"]),
                    created_at=row["created_at"],
                    kind=str(row.get("kind", "unknown")),
                    duration_ms=int(float(duration) * 1000) if duration else None,
                    recording_ready=status in (None, "ready"),
                )
            )
        return out

    async def download(self, ref, event_id):
        from ring_doorbell import exceptions as rex

        device = await self._device(ref)
        try:
            data = await device.async_recording_download(int(event_id))
        except rex.RingError as exc:
            raise _translate(exc) from None
        if not data:
            raise NotAvailable("no subscription or empty recording")
        return data

    async def close(self) -> None:
        await self._auth.async_close()
