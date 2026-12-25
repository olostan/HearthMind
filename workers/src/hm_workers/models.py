"""Pinned model registry: `hm-models fetch|verify|list|revs`.

Files live in $HM_MODEL_DIR/<name>/<path>. Nothing is downloaded at service run time.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import sys
from pathlib import Path

import httpx

USER_AGENT = "hearthmind-models/0.1"

# Output-contract version of each processor (schemas/CONTRACT.md section 3).
PROCESSOR_VERSIONS = {"probe": "1", "perceive": "2", "identify": "1", "transcribe": "3"}

# Which pinned models implement each processor (order is part of model_rev).
PROCESSOR_MODELS = {
    "probe": (),
    "perceive": ("detector",),
    "identify": ("face-yunet", "face-sface", "appearance-dinov2-s"),
    "transcribe": ("speech", "diar-segmentation", "diar-embedding", "audio-ced-tiny"),
}
# The OCR endpoint of hm-embed-server; not a job processor.
OCR_MODELS = ("ocr-det", "ocr-rec-eslav")
DEFAULTS = {
    "detector": "detector-rfdetr-nano",
    "speech": "speech-whisper-small",
    "embed": "embed-bge-m3",
}


def lock_path() -> Path:
    env = os.environ.get("HM_MODEL_LOCK")
    return Path(env) if env else Path(__file__).resolve().parents[2] / "models.lock.json"


def load_lock() -> dict:
    return json.loads(lock_path().read_text())["models"]


def model_dir() -> Path:
    return Path(os.environ.get("HM_MODEL_DIR", "/var/lib/hearthmind/models"))


def selected(role: str) -> str:
    return os.environ.get(f"HM_{role.upper()}_MODEL", DEFAULTS.get(role, role))


def path_of(name: str, rel: str = "") -> Path:
    base = model_dir() / name
    path = base / rel if rel else base
    if not path.exists():
        raise FileNotFoundError(f"model {name} is not installed; run: hm-models fetch {name}")
    return path


def rev_of(name: str) -> str:
    return f"{name}@{load_lock()[name]['revision'][:12]}"


def model_rev(processor: str) -> str:
    return "+".join(rev_of(selected(m)) for m in PROCESSOR_MODELS[processor])


def ocr_rev() -> str:
    return "+".join(rev_of(m) for m in OCR_MODELS)


def verify(name: str, root: Path | None = None) -> list[str]:
    """Return the files that are missing or whose checksum differs."""
    root = root or model_dir()
    bad = []
    for rel, meta in load_lock()[name]["files"].items():
        path = root / name / rel
        if not path.is_file() or path.stat().st_size != meta["size"]:
            bad.append(rel)
            continue
        with path.open("rb") as f:
            if hashlib.file_digest(f, "sha256").hexdigest() != meta["sha256"]:
                bad.append(rel)
    return bad


def _download(client: httpx.Client, url: str, part: Path, size: int, attempts: int = 20) -> None:
    """Stream into `part`, resuming with Range requests after dropped connections."""
    for attempt in range(attempts):
        have = part.stat().st_size if part.exists() else 0
        if have == size:
            return
        if have > size:
            part.unlink()
            have = 0
        headers = {"Range": f"bytes={have}-"} if have else {}
        try:
            with client.stream("GET", url, headers=headers) as response:
                response.raise_for_status()
                mode = "ab" if response.status_code == 206 else "wb"
                with part.open(mode) as out:
                    for chunk in response.iter_bytes(1 << 20):
                        out.write(chunk)
        except httpx.TransportError:
            if attempt == attempts - 1:
                raise
    if part.stat().st_size != size:
        raise RuntimeError("download incomplete")


def fetch(name: str, client: httpx.Client, root: Path | None = None) -> None:
    root = root or model_dir()
    entry = load_lock()[name]
    for rel in verify(name, root):
        meta = entry["files"][rel]
        target = root / name / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        part = target.with_name(target.name + ".part")
        url = f"https://huggingface.co/{entry['repo']}/resolve/{entry['revision']}/{rel}"
        _download(client, url, part, meta["size"])
        with part.open("rb") as f:
            if hashlib.file_digest(f, "sha256").hexdigest() != meta["sha256"]:
                part.unlink()
                raise RuntimeError(f"checksum mismatch for {name}/{rel}")
        part.replace(target)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="hm-models", description=__doc__)
    ap.add_argument("command", choices=["fetch", "verify", "list", "revs"])
    ap.add_argument("names", nargs="*", help="default: the selected runtime models")
    args = ap.parse_args(argv)
    lock = load_lock()
    if args.command == "list":
        for name, e in lock.items():
            print(f"{name}\t{e['size'] / 1e6:.0f} MB\t{e['license']}\t{e['repo']}")
        return 0
    if args.command == "revs":
        for processor in PROCESSOR_MODELS:
            print(f"{processor}\t{model_rev(processor)}\t{PROCESSOR_VERSIONS[processor]}")
        print(f"embed\t{rev_of(selected('embed'))}")
        print(f"ocr\t{ocr_rev()}")
        return 0
    names = args.names or sorted(
        {selected(m) for ms in PROCESSOR_MODELS.values() for m in ms}
        | {selected("embed"), *OCR_MODELS}
    )
    unknown = [n for n in names if n not in lock]
    if unknown:
        ap.error(f"unknown model: {', '.join(unknown)}")
    failed = False
    with httpx.Client(follow_redirects=True, timeout=120,
                      headers={"User-Agent": USER_AGENT}) as client:
        for name in names:
            if args.command == "fetch":
                fetch(name, client)
            bad = verify(name)
            failed |= bool(bad)
            print(f"{name}: {'BAD ' + ', '.join(bad) if bad else 'ok'}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
