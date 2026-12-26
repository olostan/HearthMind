"""Minimal container checks; analysis happens in the workers, not here."""

from __future__ import annotations

from datetime import datetime
from pathlib import Path

import av


def inspect(path: Path) -> tuple[int | None, datetime | None]:
    """Return (duration_ms, container creation time). Raises ValueError if not a video."""
    try:
        with av.open(str(path)) as container:
            if not container.streams.video:
                raise ValueError("no video stream")
            stream = container.streams.video[0]
            if next(container.decode(stream), None) is None:
                raise ValueError("no decodable frame")
            duration = container.duration // 1000 if container.duration else None
            created = container.metadata.get("creation_time")
    except av.FFmpegError as exc:
        raise ValueError(f"unreadable media: {type(exc).__name__}") from None
    stamp = None
    if created:
        try:
            parsed = datetime.fromisoformat(created.replace("Z", "+00:00"))
            # A zone-less or epoch value is not a trustworthy event time.
            if parsed.tzinfo and parsed.year >= 2010:
                stamp = parsed
        except ValueError:
            pass
    return duration, stamp
