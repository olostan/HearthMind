"""Manual import: copy videos into the spool. Originals are never moved or modified."""

from __future__ import annotations

import argparse
import logging
import shutil
import sys
from datetime import UTC, datetime
from pathlib import Path

from .fsutil import remove_tree, safe_id, sha256_file
from .media import inspect
from .spool import BundleMeta, Spool, rfc3339

VIDEO_SUFFIXES = {".mp4", ".mov", ".mkv", ".m4v", ".webm", ".avi"}


def import_file(spool: Spool, path: Path, camera: str, namespace: str = "manual",
                start: datetime | None = None, use_mtime: bool = False) -> tuple[str, str]:
    """Returns (bundle_id, "published"|"already_ready"|"already_stored")."""
    duration, container_time = inspect(path)
    digest = sha256_file(path)
    basis, when = "unknown", None
    if start:
        basis, when = "operator", start
    elif container_time:
        basis, when = "container", container_time
    elif use_mtime:
        basis, when = "file_mtime", datetime.fromtimestamp(path.stat().st_mtime, UTC)
    # Fallback occurrence key: source context + time + content.
    stamp = str(int(when.timestamp() * 1000)) if when else "notime"
    bundle_id = safe_id(f"manual-{camera}-{stamp}-{digest[:32]}")
    if spool.is_ready(bundle_id):
        return bundle_id, "already_ready"
    receipt = spool.receipt(bundle_id)
    if receipt and receipt.get("status") in ("stored", "duplicate"):
        return bundle_id, "already_stored"
    staged = spool.stage(bundle_id)
    try:
        shutil.copyfile(path, staged / "media.mp4")
        if sha256_file(staged / "media.mp4") != digest:
            raise ValueError("source changed while copying")
        spool.publish(staged, BundleMeta(
            bundle_id=bundle_id, provider="manual", namespace=namespace, camera_ref=camera,
            event_id=None, event_kind="manual", source_time=rfc3339(when) if when else None,
            start=rfc3339(when) if when else None, time_basis=basis, duration_ms=duration,
        ))
    finally:
        remove_tree(staged)
    return bundle_id, "published"


def _aware(text: str) -> datetime:
    value = datetime.fromisoformat(text.replace("Z", "+00:00"))
    if value.tzinfo is None:
        raise argparse.ArgumentTypeError("timestamp needs a UTC offset, e.g. +02:00 or Z")
    return value


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="hm-import", description=__doc__)
    ap.add_argument("paths", nargs="+", type=Path, help="video files or folders")
    ap.add_argument("--spool", required=True, type=Path)
    ap.add_argument("--camera", required=True, help="camera slug registered in the core")
    ap.add_argument("--namespace", default="manual")
    ap.add_argument("--start", type=_aware, help="event time (single file only)")
    ap.add_argument("--use-mtime", action="store_true",
                    help="use file modification time when the container has none")
    ap.add_argument("--min-free-bytes", type=int, default=5 * 1024**3)
    args = ap.parse_args(argv)
    logging.basicConfig(level=logging.INFO, format="%(message)s")

    files: list[Path] = []
    for p in args.paths:
        if p.is_dir():
            files += sorted(f for f in p.rglob("*")
                            if f.is_file() and f.suffix.lower() in VIDEO_SUFFIXES)
        else:
            files.append(p)
    if args.start and len(files) != 1:
        ap.error("--start applies to exactly one file")

    spool = Spool(args.spool)
    failed = 0
    for index, path in enumerate(files, 1):
        if spool.free_bytes() - args.min_free_bytes < path.stat().st_size:
            print("disk space below the reserve; stopping", file=sys.stderr)
            return 3
        try:
            _, outcome = import_file(spool, path, args.camera, args.namespace,
                                     args.start, args.use_mtime)
            print(f"[{index}/{len(files)}] {outcome}")
        except (ValueError, OSError) as exc:
            failed += 1
            print(f"[{index}/{len(files)}] failed: {type(exc).__name__}", file=sys.stderr)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
