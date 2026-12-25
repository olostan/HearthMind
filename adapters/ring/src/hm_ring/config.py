"""Operator configuration (TOML). An empty camera allowlist downloads nothing."""

from __future__ import annotations

import json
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
    download_days: int = 3  # only recordings this recent are fetched; 0 means all
    control_port: int = 18092  # loopback only, used by `serve`
    control_token_file: Path | None = None

    @property
    def allowlist_path(self) -> Path:
        """Cameras chosen in the web app; replaces `cameras` when present."""
        return self.state_dir / "allowlist.json"

    @property
    def days_path(self) -> Path:
        """Chosen in the web app; replaces `download_days` when present."""
        return self.state_dir / "days.json"

    @property
    def auto_flag(self) -> Path:
        return self.state_dir / "AUTO"

    @property
    def new_only_path(self) -> Path:
        """When automatic downloads were switched on; older recordings are left at Ring."""
        return self.state_dir / "new_since.json"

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
        if raw.get("control_token_file"):
            raw["control_token_file"] = Path(raw["control_token_file"])
        cfg = cls(**raw)
        if cfg.allowlist_path.is_file():
            cfg.cameras = tuple(json.loads(cfg.allowlist_path.read_text()))
        if cfg.days_path.is_file():
            cfg.download_days = int(json.loads(cfg.days_path.read_text()))
        return cfg

    def ensure_dirs(self) -> None:
        self.state_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
        self.state_dir.chmod(0o700)
