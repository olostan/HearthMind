"""Reconciliation cycle: spool receipts, history enumeration, downloads, scan reports."""

from __future__ import annotations

import asyncio
import json
import logging
import random
import time
from datetime import UTC, datetime, timedelta
from itertools import zip_longest

from .client import AuthRequired, Client, NotAvailable, ProviderError
from .config import Config
from .fsutil import remove_tree, safe_id
from .ledger import SCAN_STATE, Ledger
from .media import inspect
from .spool import BundleMeta, Spool, now_rfc3339, rfc3339

log = logging.getLogger("hm_ring")

KINDS = {"motion": "motion", "ding": "ding", "on_demand": "on_demand"}
MAX_PAGES = 2000


class Syncer:
    def __init__(self, cfg: Config, client: Client, ledger: Ledger, spool: Spool,
                 sleep=asyncio.sleep, clock=time.time):
        self.cfg, self.client, self.ledger, self.spool = cfg, client, ledger, spool
        self._sleep, self._clock = sleep, clock
        self.namespace = ledger.stable_random("namespace")

    def disabled(self) -> bool:
        return self.cfg.kill_switch.exists()

    async def _pace(self) -> None:
        if self.cfg.request_interval_s:
            await self._sleep(self.cfg.request_interval_s * random.uniform(0.7, 1.5))

    async def _retrying(self, call, attempts: int = 4):
        for attempt in range(attempts):
            await self._pace()
            try:
                return await call()
            except (AuthRequired, NotAvailable):
                raise
            except ProviderError:
                if attempt == attempts - 1:
                    raise
                await self._sleep(min(60, 2 ** (attempt + 1)) * random.uniform(0.5, 1.5))
        raise AssertionError("unreachable")

    # -- recovery -----------------------------------------------------------------

    def reconcile_spool(self) -> None:
        """Make the ledger agree with what is durably on disk after any crash."""
        for row in self.ledger.by_state("DISCOVERED", "DOWNLOADING", "FAILED", "READY"):
            cam, eid, bid = row["camera_ref"], row["event_id"], row["bundle_id"]
            receipt = self.spool.receipt(bid)
            if receipt and receipt.get("status") in ("stored", "duplicate"):
                self.ledger.set(cam, eid, state="ACKNOWLEDGED", last_error=None)
            elif receipt and receipt.get("status") == "rejected" and not self.spool.is_ready(bid):
                if row["state"] == "READY":
                    self.ledger.set(cam, eid, state="REJECTED",
                                    last_error=str(receipt.get("reason"))[:200])
            elif self.spool.is_ready(bid):
                if row["state"] != "READY":
                    self.ledger.set(cam, eid, state="READY", last_error=None)
            elif row["state"] in ("READY", "DOWNLOADING"):
                # Neither bundle nor receipt: fetch again.
                self.ledger.set(cam, eid, state="DISCOVERED")
        for leftover in self.spool.staging.iterdir():
            remove_tree(leftover)

    # -- enumeration --------------------------------------------------------------

    async def enumerate_camera(self, ref: str) -> tuple[str | None, str | None, str | None]:
        """Walk history newest-first. Returns (window_from, window_to, error)."""
        cam = self.ledger.camera(ref)
        stop_at, cut_at_window = None, False
        if not cam["backfill_complete"] and self.since():
            # Don't list months of history that will not be downloaded. The backfill stays
            # incomplete, so widening the window later walks further back.
            stop_at = datetime.fromisoformat(self.since().replace("Z", "+00:00"))
            cut_at_window = True
        elif cam["backfill_complete"] and cam["newest_seen"]:
            newest = datetime.fromisoformat(cam["newest_seen"].replace("Z", "+00:00"))
            stop_at = newest - timedelta(hours=self.cfg.overlap_hours)
        window_to = rfc3339(datetime.fromtimestamp(self._clock(), UTC))
        older_than, oldest, newest_seen = None, None, cam["newest_seen"]
        try:
            for _ in range(MAX_PAGES):
                if self.disabled():
                    raise ProviderError("disabled by operator")
                page = await self._retrying(
                    lambda o=older_than: self.client.history(ref, self.cfg.page_size, o)
                )
                if not page:
                    break
                for ev in page:
                    start = rfc3339(ev.created_at)
                    self.ledger.discover(
                        ref, ev.event_id, safe_id(f"ring-{self.namespace[:8]}-{ref}-{ev.event_id}"),
                        KINDS.get(ev.kind, "unknown"), start, ev.duration_ms,
                    )
                    oldest = min(oldest or start, start)
                    newest_seen = max(newest_seen or start, start)
                if stop_at and min(e.created_at for e in page) < stop_at:
                    break
                next_cursor = page[-1].event_id
                if next_cursor == older_than:
                    raise ProviderError("pagination did not advance")
                older_than = next_cursor
            else:
                raise ProviderError("page limit reached")
        except ProviderError as exc:
            error = "authentication" if isinstance(exc, AuthRequired) else str(exc)
            self.ledger.set_camera(ref, last_error=error)
            if isinstance(exc, AuthRequired):
                raise
            return oldest, window_to, error
        oldest_all = min(filter(None, [cam["oldest_seen"], oldest]), default=None)
        # The watermark only records enumeration; unresolved downloads stay in the ledger.
        self.ledger.set_camera(
            ref, last_complete_scan_at=now_rfc3339(), newest_seen=newest_seen,
            oldest_seen=oldest_all, backfill_complete=int(not cut_at_window), last_error=None,
        )
        window_from = rfc3339(stop_at) if stop_at else (oldest_all or window_to)
        return window_from, window_to, None

    # -- download -----------------------------------------------------------------

    def _backoff(self, attempts: int) -> float:
        return self._clock() + min(6 * 3600, 60 * 2 ** min(attempts, 10)) * random.uniform(0.8, 1.2)

    def since(self) -> str:
        """Start of the download window; empty when everything is wanted."""
        start = ""
        if self.cfg.download_days > 0:
            cutoff = self._clock() - self.cfg.download_days * 86400
            start = rfc3339(datetime.fromtimestamp(cutoff, UTC))
        if self.cfg.new_only_path.is_file():
            start = max(start, json.loads(self.cfg.new_only_path.read_text()))
        return start

    async def download_due(self, budget: int) -> int:
        """Newest first, taking turns between cameras so that none takes the whole batch."""
        since = self.since()
        queues = [self.ledger.due(ref, self._clock(), since) for ref in self.cfg.cameras]
        used = 0
        for row in (r for turn in zip_longest(*queues) for r in turn if r is not None):
            if used >= budget or self.disabled():
                break
            if self.spool.free_bytes() < self.cfg.min_free_bytes:
                log.error("disk below high-water mark; downloads stopped (nothing deleted)")
                self.ledger.set_meta("blocked", "disk_low")
                break
            self.ledger.set_meta("blocked", "")
            used += 1
            await self._download(row)
        return used

    async def _download(self, row) -> None:
        ref, eid, bid = row["camera_ref"], row["event_id"], row["bundle_id"]
        if self.spool.is_ready(bid):
            self.ledger.set(ref, eid, state="READY")
            return
        attempts = row["attempts"] + 1
        self.ledger.set(ref, eid, state="DOWNLOADING", attempts=attempts)
        try:
            data = await self._retrying(lambda: self.client.download(ref, eid), attempts=2)
            staged = self.spool.stage(bid)
            media = staged / "media.mp4"
            media.write_bytes(data)
            duration, _ = inspect(media)
            record = self.spool.publish(
                staged,
                BundleMeta(
                    bundle_id=bid, provider="ring", namespace=self.namespace, camera_ref=ref,
                    event_id=eid, event_kind=row["kind"], source_time=row["start"],
                    start=row["start"], time_basis="provider" if row["start"] else "unknown",
                    duration_ms=duration or row["duration_ms"],
                ),
            )
        except AuthRequired:
            self.ledger.set(ref, eid, state="DISCOVERED", attempts=attempts - 1)
            raise
        except NotAvailable as exc:
            state = "UNAVAILABLE" if attempts >= 5 else "FAILED"
            self.ledger.set(ref, eid, state=state, last_error=str(exc),
                            next_attempt_at=self._backoff(attempts))
        except (ProviderError, ValueError, OSError) as exc:
            remove_tree(self.spool.staging / bid)
            if isinstance(exc, OSError):  # the message would contain local paths
                reason = f"OSError errno={exc.errno}"
            else:
                reason = f"{type(exc).__name__}: {exc}"[:200]
            self.ledger.set(ref, eid, state="FAILED", last_error=reason,
                            next_attempt_at=self._backoff(attempts))
        else:
            self.ledger.set(ref, eid, state="READY", sha256=record["sha256"],
                            size=record["size"], last_error=None)

    # -- cycle --------------------------------------------------------------------

    def _report(self, ref, window_from, window_to, error) -> None:
        if window_from is None or window_to is None:
            window_from = window_to = window_to or now_rfc3339()
        events = [
            {"event_id": r["event_id"], "start": r["start"], "kind": r["kind"],
             "state": SCAN_STATE.get(r["state"], "pending")}
            for r in self.ledger.window(ref, window_from, window_to)
        ]
        self.spool.write_scan(
            safe_id(f"ring-{ref}-{int(self._clock() * 1000)}"),
            {"provider": "ring", "namespace": self.namespace, "camera_ref": ref,
             "scanned_at": now_rfc3339(), "window_from": window_from, "window_to": window_to,
             "completed": error is None, "error": error, "events": events},
        )

    async def run_once(self) -> str:
        """One reconciliation cycle. Returns a status word, also stored in the ledger."""
        self.reconcile_spool()
        status = await self._cycle()
        self.ledger.set_meta("status", status)
        self.ledger.set_meta("last_cycle_at", now_rfc3339())
        return status

    async def _cycle(self) -> str:
        if self.disabled():
            return "disabled"
        if not self.cfg.cameras:
            return "no_cameras_allowed"
        status, scans = "ok", []
        try:
            for ref in self.cfg.cameras:
                window_from, window_to, error = await self.enumerate_camera(ref)
                scans.append((ref, window_from, window_to, error))
                if error:
                    status = "degraded"
            # Pending downloads are retried even when enumeration failed.
            await self.download_due(self.cfg.max_downloads_per_cycle)
        except AuthRequired:
            for ref in self.cfg.cameras:
                self._report(ref, None, None, "authentication")
            return "auth_required"
        for scan in scans:
            self._report(*scan)
        if self.ledger.meta("blocked") == "disk_low":
            status = "disk_low"
        return status
