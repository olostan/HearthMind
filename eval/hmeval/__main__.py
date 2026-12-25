"""python -m hmeval check|import-commands|seed|run|calibrate"""

from __future__ import annotations

import argparse
import getpass
import json
import os
import shlex
import sys
from datetime import datetime, timedelta
from pathlib import Path

from . import calibrate, manifest, runner, seed
from .client import APIError, Client


def _base(value: str | None) -> datetime | None:
    if not value:
        return None
    base = datetime.fromisoformat(value)
    if base.tzinfo is None:
        raise manifest.Invalid("--base needs a UTC offset")
    return base.replace(microsecond=0)


def _login(args) -> Client:
    client = Client(args.url)
    if args.password_file:
        password = Path(args.password_file).read_text().strip()
    else:
        password = os.environ.get("HMEVAL_PASSWORD") or getpass.getpass("password: ")
    client.login(args.user, password)
    return client


def _import_commands(data: dict, path: Path, base: datetime, hearthd: str) -> str:
    lines = [f"# base time: {base.isoformat()}  (pass the same value as --base)"]
    for camera in data["cameras"]:
        slug = shlex.quote(camera["slug"])
        lines.append(f"{hearthd} camera add {slug} {shlex.quote(camera.get('name', slug))}")
        lines.append(f"{hearthd} camera allow {slug} capture analysis identity")
    for clip in data["clips"]:
        file = shlex.quote(str((path.parent / clip["file"]).resolve()))
        start = manifest.clip_start(clip, base).isoformat()
        lines.append(f"{hearthd} import {shlex.quote(clip['camera'])} {file} -start {start}")
    return "\n".join(lines)


def _placeholders(data: dict, path: Path) -> int:
    """Unique dummy files for a synthetic set. They are not playable video."""
    made = 0
    for clip in data["clips"]:
        target = path.parent / clip["file"]
        if not target.exists():
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(f"HearthMind synthetic placeholder {clip['key']}\n".encode())
            made += 1
    return made


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="hmeval", description=__doc__)
    sub = ap.add_subparsers(dest="command", required=True)
    for name in ("check", "placeholders", "import-commands", "seed", "run"):
        p = sub.add_parser(name)
        p.add_argument("manifest", type=Path)
        if name in ("import-commands", "seed", "run"):
            p.add_argument("--base", help="ISO time that offset_s clips count from")
        if name == "import-commands":
            p.add_argument("--hearthd", default="hearthd -config CONFIG")
        if name in ("seed", "run"):
            p.add_argument("--url", default="http://127.0.0.1:8490")
            p.add_argument("--user", required=True)
            p.add_argument("--password-file", help="else HMEVAL_PASSWORD or a prompt")
        if name == "seed":
            p.add_argument("--worker-token-file", required=True)
            p.add_argument("--perceive-version", default="2")
        if name == "run":
            p.add_argument("--count-possible", action="store_true",
                           help="treat 'possible' identities as claims")
            p.add_argument("--out", type=Path)
    p = sub.add_parser("calibrate")
    p.add_argument("pairs", type=Path)
    args = ap.parse_args(argv)
    try:
        if args.command == "calibrate":
            result = calibrate.calibrate(json.loads(args.pairs.read_text()))
            print(json.dumps(result, indent=1))
            yaml = calibrate.config_yaml(result)
            print(yaml or "no thresholds recommended", file=sys.stderr)
            return 0 if yaml else 2
        data = manifest.load(args.manifest)
        if args.command == "check":
            print(f"ok: {len(data['clips'])} clips, {len(data.get('questions', []))} questions")
        elif args.command == "placeholders":
            if not data.get("synthetic"):
                raise manifest.Invalid("placeholders are only for a synthetic manifest")
            print(f"created {_placeholders(data, args.manifest)} files")
        elif args.command == "import-commands":
            base = _base(args.base) or (datetime.now().astimezone() - timedelta(days=1)).replace(
                microsecond=0)
            print(_import_commands(data, args.manifest, base, args.hearthd))
        elif args.command == "seed":
            token = Path(args.worker_token_file).read_text().strip()
            print(json.dumps(seed.seed(
                _login(args), seed.Worker(args.url, token), data, _base(args.base),
                {"probe": "1", "perceive": args.perceive_version, "identify": "1"}, {})))
        else:
            report = runner.run(_login(args), data, _base(args.base), args.count_possible)
            text = json.dumps(report, indent=1, ensure_ascii=False)
            if args.out:
                args.out.write_text(text + "\n", encoding="utf-8")
            print(text)
            return 0 if not report["coverage"]["clips_missing"] else 2
    except (manifest.Invalid, APIError, OSError, ValueError) as exc:
        print(f"hmeval: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
