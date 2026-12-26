import asyncio
import json
from datetime import UTC, datetime, timedelta
from pathlib import Path

import av
import numpy as np
import pytest

from hm_ring.client import (
    AuthRequired,
    Event,
    NotAvailable,
    ProviderError,
    RingClient,
    save_token,
)
from hm_ring.config import Config
from hm_ring.importer import main as import_main
from hm_ring.ledger import Ledger
from hm_ring.spool import Spool
from hm_ring.sync import Syncer

T0 = datetime(2026, 1, 1, tzinfo=UTC)


def make_video(path, seconds=1, shade=40):
    with av.open(str(path), "w") as c:
        s = c.add_stream("libx264", rate=5)
        s.codec_context.width, s.codec_context.height = 64, 48
        s.codec_context.pix_fmt = "yuv420p"
        for i in range(seconds * 5):
            frame = av.VideoFrame.from_ndarray(
                np.full((48, 64, 3), (shade + i) % 255, np.uint8), format="rgb24")
            c.mux(s.encode(frame))
        c.mux(s.encode())


@pytest.fixture(scope="session")
def clip(tmp_path_factory):
    path = tmp_path_factory.mktemp("v") / "a.mp4"
    make_video(path)
    return path.read_bytes()


class Fake:
    def __init__(self, clip, n=5):
        self.clip = clip
        # Newest first; every event has identical bytes on purpose.
        self.events = [Event(str(1000 + i), T0 + timedelta(hours=i), "motion", 1000)
                       for i in range(n)][::-1]
        self.failures: dict[str, list[Exception]] = {}
        self.history_calls = []
        self.downloads = []

    async def cameras(self):
        return []

    async def history(self, ref, limit, older_than):
        self.history_calls.append(older_than)
        if self.failures.get("history"):
            raise self.failures["history"].pop(0)
        rows = self.events
        if older_than:
            ids = [e.event_id for e in rows]
            rows = rows[ids.index(older_than) + 1:]
        return rows[:limit]

    async def download(self, ref, event_id):
        if self.failures.get(event_id):
            raise self.failures[event_id].pop(0)
        self.downloads.append(event_id)
        return self.clip

    async def close(self):
        pass


@pytest.fixture
def env(tmp_path, clip):
    cfg = Config(spool_dir=tmp_path / "spool", state_dir=tmp_path / "state", cameras=("cam1",),
                 page_size=2, request_interval_s=0, min_free_bytes=0, download_days=0)
    cfg.ensure_dirs()
    fake, ledger, spool = Fake(clip), Ledger(cfg.ledger_path), Spool(cfg.spool_dir)

    async def nosleep(_):
        pass

    return cfg, fake, ledger, spool, Syncer(cfg, fake, ledger, spool, sleep=nosleep)


def run(syncer):
    return asyncio.run(syncer.run_once())


def bundles(spool):
    return sorted(p.name for p in spool.ready.iterdir())


def scans(spool):
    # Names end in a millisecond stamp; file times are too coarse to order by.
    files = sorted(spool.scans.iterdir(), key=lambda p: p.name)
    return [json.loads(p.read_text()) for p in files]


def ack(spool, bundle_id, status="stored"):
    (spool.receipts / f"{bundle_id}.json").write_text(json.dumps(
        {"schema": 1, "bundle_id": bundle_id, "status": status}))


def test_empty_allowlist_downloads_nothing(env):
    cfg, fake, _, spool, s = env
    cfg.cameras = ()
    assert run(s) == "no_cameras_allowed"
    assert not fake.history_calls and not bundles(spool)


def test_backfill_paginates_and_keeps_identical_bytes_distinct(env):
    _, fake, ledger, spool, s = env
    assert run(s) == "ok"
    assert len(bundles(spool)) == 5
    assert fake.downloads == ["1004", "1003", "1002", "1001", "1000"]  # newest first
    meta = json.loads((spool.ready / bundles(spool)[0] / "meta.json").read_text())
    assert meta["provider"] == "ring" and meta["time_basis"] == "provider"
    assert meta["size"] > 0 and len(meta["sha256"]) == 64
    report = scans(spool)[-1]
    assert report["completed"] and [e["state"] for e in report["events"]] == ["ready"] * 5
    assert ledger.camera("cam1")["backfill_complete"] == 1


def test_only_recent_recordings_newest_first_with_cameras_taking_turns(env):
    cfg, fake, ledger, _, s = env
    cfg.cameras, cfg.download_days, cfg.max_downloads_per_cycle = ("cam1", "cam2"), 1, 4
    # Events are at T0+0h..4h, so a day before T0+26h leaves 1002..1004 in the window.
    s._clock = lambda: (T0 + timedelta(hours=26)).timestamp()
    assert run(s) == "ok"
    assert fake.downloads == ["1004", "1004", "1003", "1003"]
    assert ledger.counts() == {"READY": 4, "DISCOVERED": 4}  # listed back to the window only
    cfg.download_days = 0  # widening the window later picks up the older ones
    assert run(s) == "ok"
    assert fake.downloads[4:] == ["1002", "1002", "1001", "1001"]


def test_listing_stops_at_the_window_and_resumes_when_widened(env):
    cfg, fake, ledger, _, s = env
    cfg.download_days = 1
    s._clock = lambda: (T0 + timedelta(hours=27, minutes=30)).timestamp()
    assert run(s) == "ok"
    assert fake.downloads == ["1004"]
    assert len(fake.history_calls) == 1  # one page reaches past the window
    assert not ledger.camera("cam1")["backfill_complete"]
    cfg.download_days = 0
    assert run(s) == "ok"
    assert sorted(fake.downloads) == ["1000", "1001", "1002", "1003", "1004"]
    assert ledger.camera("cam1")["backfill_complete"]


def test_receipts_acknowledge_and_rescan_is_idempotent(env):
    _, fake, ledger, spool, s = env
    run(s)
    for name in bundles(spool):
        ack(spool, name)
        for f in (spool.ready / name).iterdir():
            f.unlink()
        (spool.ready / name).rmdir()
    run(s)
    assert ledger.counts() == {"ACKNOWLEDGED": 5}
    assert len(fake.downloads) == 5


def test_late_event_inside_overlap_is_found(env):
    _, fake, ledger, spool, s = env
    run(s)
    fake.events.insert(1, Event("999", T0 + timedelta(hours=3, minutes=30), "ding", None))
    run(s)
    assert ledger.get("cam1", "999")["state"] == "READY"


def test_lost_bundle_without_receipt_is_refetched(env):
    _, fake, ledger, spool, s = env
    run(s)
    name = bundles(spool)[0]
    for f in (spool.ready / name).iterdir():
        f.unlink()
    (spool.ready / name).rmdir()
    run(s)
    assert name in bundles(spool) and len(fake.downloads) == 6


def test_crash_between_publish_and_ledger_update(env):
    _, fake, ledger, spool, s = env
    run(s)
    ledger.db.execute("UPDATE events SET state='DOWNLOADING'")
    run(s)
    assert ledger.counts() == {"READY": 5} and len(fake.downloads) == 5


def test_failed_download_stays_pending_while_newer_succeed(env):
    _, fake, ledger, spool, s = env
    fake.failures["1001"] = [ProviderError("x"), ProviderError("x")]
    run(s)
    row = ledger.get("cam1", "1001")
    assert row["state"] == "FAILED" and row["next_attempt_at"] > 0
    assert ledger.get("cam1", "1004")["state"] == "READY"
    ledger.set("cam1", "1001", next_attempt_at=0)
    run(s)
    assert ledger.get("cam1", "1001")["state"] == "READY"


def test_unavailable_is_recorded_not_dropped(env):
    _, fake, ledger, spool, s = env
    fake.failures["1002"] = [NotAvailable("gone")] * 10
    for _ in range(5):
        run(s)
        ledger.set("cam1", "1002", next_attempt_at=0)
    assert ledger.get("cam1", "1002")["state"] == "UNAVAILABLE"


def test_corrupt_media_is_never_published(env):
    _, fake, ledger, spool, s = env
    fake.clip = b"not a video"
    run(s)
    assert not bundles(spool) and not list(spool.staging.iterdir())
    assert ledger.counts() == {"FAILED": 5}


def test_auth_failure_reports_incomplete_scan(env):
    _, fake, _, spool, s = env
    fake.failures["history"] = [AuthRequired("authentication")]
    assert run(s) == "auth_required"
    assert scans(spool)[-1]["completed"] is False
    assert scans(spool)[-1]["error"] == "authentication"


def test_transient_history_errors_retry_then_report_incomplete(env):
    _, fake, ledger, spool, s = env
    fake.failures["history"] = [ProviderError("x")] * 3
    assert run(s) == "ok"
    fake.failures["history"] = [ProviderError("x")] * 4
    assert run(s) == "degraded"
    assert scans(spool)[-1]["completed"] is False


def test_disk_high_water_stops_without_deleting(env):
    cfg, _, _, spool, s = env
    cfg.min_free_bytes = 2**62
    assert run(s) == "disk_low"
    assert not bundles(spool)
    assert scans(spool)[-1]["events"][0]["state"] == "pending"


def test_kill_switch(env):
    cfg, fake, _, _, s = env
    cfg.kill_switch.touch()
    assert run(s) == "disabled" and not fake.history_calls


def test_token_is_private(tmp_path):
    save_token(tmp_path / "t.json", {"access_token": "x"})
    assert (tmp_path / "t.json").stat().st_mode & 0o777 == 0o600


def test_config_rejects_unknown_keys(tmp_path):
    p = tmp_path / "r.toml"
    p.write_text('spool_dir="a"\nstate_dir="b"\ncamera=["x"]\n')
    with pytest.raises(ValueError):
        Config.load(p)


def test_manual_import_idempotent_and_honest_about_time(tmp_path, capsys):
    src = tmp_path / "in"
    src.mkdir()
    make_video(src / "one.mp4", shade=10)
    (src / "bad.mp4").write_bytes(b"junk")
    spool = Spool(tmp_path / "spool")
    args = [str(src), "--spool", str(spool.root), "--camera", "porch", "--min-free-bytes", "0"]
    assert import_main(args) == 1  # the corrupt file is reported
    assert import_main(args) == 1
    assert len(bundles(spool)) == 1
    meta = json.loads((spool.ready / bundles(spool)[0] / "meta.json").read_text())
    assert meta["start"] is None and meta["time_basis"] == "unknown" and meta["event_id"] is None
    assert (src / "one.mp4").exists()
    assert "already_ready" in capsys.readouterr().out


def test_output_matches_shared_contract_fixtures(env):
    _, _, _, spool, s = env
    run(s)
    fixtures = Path(__file__).resolve().parents[3] / "schemas" / "fixtures"
    meta = json.loads((spool.ready / bundles(spool)[0] / "meta.json").read_text())
    assert set(meta) == set(json.loads((fixtures / "spool_meta.json").read_text()))
    assert set(scans(spool)[-1]) == set(json.loads((fixtures / "spool_scan.json").read_text()))


def test_download_follows_the_playback_link_and_only_over_https():
    class Device:
        def __init__(self, url):
            self.url = url

        async def async_recording_url(self, recording_id):
            return self.url

    class Ring(RingClient):
        def __init__(self, url):
            self._devices = {"cam1": Device(url)}
            self.fetched = []

        async def _fetch(self, url):
            self.fetched.append(url)
            return b"video"

    ok = Ring("https://files.example/x")
    assert asyncio.run(ok.download("cam1", "7")) == b"video"
    for url, error in (("http://files.example/x", ProviderError), (None, NotAvailable)):
        bad = Ring(url)
        with pytest.raises(error):
            asyncio.run(bad.download("cam1", "7"))
        assert bad.fetched == []
