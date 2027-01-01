"""Spool writer (schemas/CONTRACT.md section 1). The core is the only reader."""

from __future__ import annotations

import json
import os
import shutil
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path

from .fsutil import fsync_dir, remove_tree, sha256_file, write_json

SCHEMA = 1


def now_rfc3339() -> str:
    return datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def rfc3339(value: datetime) -> str:
    return value.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


@dataclass
class BundleMeta:
    bundle_id: str
    provider: str
    namespace: str
    camera_ref: str
    event_id: str | None = None
    event_kind: str = "unknown"
    source_time: str | None = None
    start: str | None = None
    time_basis: str = "unknown"
    time_uncertainty_ms: int | None = None
    duration_ms: int | None = None
    extra: dict = field(default_factory=dict)


class Spool:
    def __init__(self, root: Path | str):
        self.root = Path(root)
        self.staging = self.root / "staging"
        self.ready = self.root / "ready"
        self.receipts = self.root / "receipts"
        self.scans = self.root / "scans"
        for d in (self.staging, self.ready, self.receipts, self.scans):
            d.mkdir(parents=True, exist_ok=True, mode=0o750)

    def free_bytes(self) -> int:
        return shutil.disk_usage(self.root).free

    def is_ready(self, bundle_id: str) -> bool:
        return (self.ready / bundle_id / "meta.json").is_file()

    def receipt(self, bundle_id: str) -> dict | None:
        try:
            return json.loads((self.receipts / f"{bundle_id}.json").read_text())
        except (FileNotFoundError, json.JSONDecodeError):
            return None

    def stage(self, bundle_id: str) -> Path:
        """Fresh staging directory; leftovers from a crash are discarded."""
        path = self.staging / bundle_id
        remove_tree(path)
        path.mkdir()
        # The core runs as another user in a shared group and must be able to
        # remove or quarantine the bundle.
        path.chmod(0o2770)
        return path

    def publish(self, staged: Path, meta: BundleMeta) -> dict:
        """Verify staged media.mp4, add meta.json and publish with one directory rename."""
        media = staged / "media.mp4"
        size = media.stat().st_size
        if size == 0:
            raise ValueError("empty media")
        os.chmod(media, 0o640)
        with media.open("rb") as f:
            os.fsync(f.fileno())
        record = {
            "schema": SCHEMA,
            **meta.__dict__,
            "media_file": "media.mp4",
            "sha256": sha256_file(media),
            "size": size,
            "downloaded_at": now_rfc3339(),
        }
        write_json(staged / "meta.json", record)
        fsync_dir(staged)
        target = self.ready / meta.bundle_id
        if target.exists():  # published before a crash; the first publish wins
            remove_tree(staged)
            return json.loads((target / "meta.json").read_text())
        os.rename(staged, target)
        fsync_dir(self.ready)
        fsync_dir(self.staging)
        return record

    def write_scan(self, name: str, report: dict) -> None:
        write_json(self.scans / f"{name}.json", {"schema": SCHEMA, **report})
