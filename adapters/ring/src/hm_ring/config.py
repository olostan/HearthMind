"""Operator configuration (TOML). An empty camera allowlist downloads nothing."""

from __future__ import annotations

import tomllib
from dataclasses import dataclass, fields
from pathlib import Path


@dataclass
class Config:
    spool_dir: Path
    state_dir: Path
    cameras: tuple[str, ...] = ()
    poll_interval_s: float = 300.0
    overlap_hours: float = 24.0
    page_size: int = 100
    request_interval_s: float = 2.0
    min_free_bytes: int = 20 * 1024**3
    max_downloads_per_cycle: int = 500

    @property
    def token_path(self) -> Path:
        return self.state_dir / "token.json"

    @property
    def ledger_path(self) -> Path:
        return self.state_dir / "ledger.sqlite3"

    @property
    def kill_switch(self) -> Path:
        return self.state_dir / "DISABLED"

    @classmethod
    def load(cls, path: Path | str) -> Config:
        raw = tomllib.loads(Path(path).read_text())
        unknown = set(raw) - {f.name for f in fields(cls)}
        if unknown:
            raise ValueError(f"unknown config keys: {', '.join(sorted(unknown))}")
        for key in ("spool_dir", "state_dir"):
            if key not in raw:
                raise ValueError(f"missing config key: {key}")
            raw[key] = Path(raw[key])
        raw["cameras"] = tuple(str(c) for c in raw.get("cameras", []))
        return cls(**raw)

    def ensure_dirs(self) -> None:
        self.state_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
        self.state_dir.chmod(0o700)
