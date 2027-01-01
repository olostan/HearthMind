"""Durable filesystem helpers: every publish is fsync'd before it becomes visible."""

from __future__ import annotations

import hashlib
import json
import os
import re
import shutil
from pathlib import Path


def fsync_dir(path: Path) -> None:
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def write_durable(path: Path, data: bytes, mode: int = 0o640) -> None:
    """Atomically replace `path` with `data`."""
    tmp = path.with_name(f".{path.name}.tmp")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, mode)
    try:
        os.fchmod(fd, mode)
        view = memoryview(data)
        while view:
            view = view[os.write(fd, view) :]
        os.fsync(fd)
    finally:
        os.close(fd)
    os.replace(tmp, path)
    fsync_dir(path.parent)


def write_json(path: Path, value: object, mode: int = 0o640) -> None:
    write_durable(path, json.dumps(value, sort_keys=True).encode(), mode)


def sha256_file(path: Path) -> str:
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def safe_id(text: str) -> str:
    """A bundle id allowed by the contract; long or odd input is hashed, never truncated."""
    cleaned = re.sub(r"[^A-Za-z0-9_-]", "-", text)
    if cleaned == text and 1 <= len(cleaned) <= 100:
        return cleaned
    digest = hashlib.sha256(text.encode()).hexdigest()[:24]
    return f"{cleaned[:70]}-{digest}"


def remove_tree(path: Path) -> None:
    shutil.rmtree(path, ignore_errors=True)
