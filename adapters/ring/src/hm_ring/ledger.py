"""Durable per-event download ledger. It works before the core exists (C0)."""

from __future__ import annotations

import sqlite3
import time
import uuid
from contextlib import contextmanager
from pathlib import Path

PENDING = ("DISCOVERED", "DOWNLOADING", "FAILED", "UNAVAILABLE")
SCAN_STATE = {
    "DISCOVERED": "pending",
    "DOWNLOADING": "pending",
    "READY": "ready",
    "ACKNOWLEDGED": "acknowledged",
    "FAILED": "failed",
    "REJECTED": "failed",
    "UNAVAILABLE": "unavailable",
}

_SCHEMA = """
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS events (
  camera_ref TEXT NOT NULL, event_id TEXT NOT NULL, bundle_id TEXT NOT NULL,
  kind TEXT NOT NULL, start TEXT, duration_ms INTEGER,
  state TEXT NOT NULL DEFAULT 'DISCOVERED', attempts INTEGER NOT NULL DEFAULT 0,
  next_attempt_at REAL NOT NULL DEFAULT 0, last_error TEXT, sha256 TEXT, size INTEGER,
  updated_at REAL NOT NULL,
  PRIMARY KEY (camera_ref, event_id));
CREATE INDEX IF NOT EXISTS events_state ON events (state, next_attempt_at);
CREATE TABLE IF NOT EXISTS cameras (
  camera_ref TEXT PRIMARY KEY, last_complete_scan_at TEXT, newest_seen TEXT,
  oldest_seen TEXT, backfill_complete INTEGER NOT NULL DEFAULT 0, last_error TEXT);
"""


class Ledger:
    def __init__(self, path: Path | str):
        self.db = sqlite3.connect(path, isolation_level=None)
        self.db.row_factory = sqlite3.Row
        self.db.execute("PRAGMA journal_mode=WAL")
        self.db.execute("PRAGMA synchronous=FULL")
        self.db.executescript(_SCHEMA)
        Path(path).chmod(0o600)

    def close(self) -> None:
        self.db.close()

    @contextmanager
    def tx(self):
        self.db.execute("BEGIN IMMEDIATE")
        try:
            yield
            self.db.execute("COMMIT")
        except BaseException:
            self.db.execute("ROLLBACK")
            raise

    def meta(self, key: str, default: str | None = None) -> str | None:
        row = self.db.execute("SELECT value FROM meta WHERE key=?", (key,)).fetchone()
        return row["value"] if row else default

    def set_meta(self, key: str, value: str) -> None:
        self.db.execute(
            "INSERT INTO meta VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
            (key, value),
        )

    def stable_random(self, key: str) -> str:
        """Random opaque identifier, generated once (namespace, hardware id)."""
        with self.tx():
            value = self.meta(key)
            if value is None:
                value = uuid.uuid4().hex
                self.set_meta(key, value)
        return value

    def discover(self, camera_ref, event_id, bundle_id, kind, start, duration_ms) -> bool:
        cur = self.db.execute(
            "INSERT OR IGNORE INTO events (camera_ref,event_id,bundle_id,kind,start,duration_ms,"
            "updated_at) VALUES (?,?,?,?,?,?,?)",
            (camera_ref, event_id, bundle_id, kind, start, duration_ms, time.time()),
        )
        return cur.rowcount == 1

    def set(self, camera_ref: str, event_id: str, **fields) -> None:
        fields["updated_at"] = time.time()
        cols = ",".join(f"{k}=?" for k in fields)  # keys are code literals
        self.db.execute(
            f"UPDATE events SET {cols} WHERE camera_ref=? AND event_id=?",
            (*fields.values(), camera_ref, event_id),
        )

    def get(self, camera_ref: str, event_id: str):
        return self.db.execute(
            "SELECT * FROM events WHERE camera_ref=? AND event_id=?", (camera_ref, event_id)
        ).fetchone()

    def by_state(self, *states: str, camera_ref: str | None = None):
        q = f"SELECT * FROM events WHERE state IN ({','.join('?' * len(states))})"
        args: list = list(states)
        if camera_ref is not None:
            q += " AND camera_ref=?"
            args.append(camera_ref)
        return self.db.execute(q + " ORDER BY start, event_id", args).fetchall()

    def due(self, camera_ref: str, now: float, since: str = ""):
        """Newest first: recent recordings are the ones the household wants to see."""
        return [r for r in reversed(self.by_state(*PENDING, camera_ref=camera_ref))
                if r["next_attempt_at"] <= now and (r["start"] or since) >= since]

    def window(self, camera_ref: str, start_from: str, start_to: str):
        return self.db.execute(
            "SELECT * FROM events WHERE camera_ref=? AND start>=? AND start<=? ORDER BY start",
            (camera_ref, start_from, start_to),
        ).fetchall()

    def camera(self, camera_ref: str):
        self.db.execute("INSERT OR IGNORE INTO cameras (camera_ref) VALUES (?)", (camera_ref,))
        return self.db.execute(
            "SELECT * FROM cameras WHERE camera_ref=?", (camera_ref,)
        ).fetchone()

    def set_camera(self, camera_ref: str, **fields) -> None:
        self.camera(camera_ref)
        cols = ",".join(f"{k}=?" for k in fields)
        self.db.execute(
            f"UPDATE cameras SET {cols} WHERE camera_ref=?", (*fields.values(), camera_ref)
        )

    def counts(self) -> dict[str, int]:
        rows = self.db.execute("SELECT state, count(*) n FROM events GROUP BY state").fetchall()
        return {r["state"]: r["n"] for r in rows}
