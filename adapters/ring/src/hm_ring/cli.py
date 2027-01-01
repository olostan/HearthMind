"""Operator CLI: hm-ring login | cameras | run | serve | status | disable | enable."""

from __future__ import annotations

import argparse
import asyncio
import getpass
import json
import logging
import os
import random
import sys

from .client import USER_AGENT, AuthRequired, ProviderError, RingClient, save_token
from .config import Config
from .control import serve
from .ledger import Ledger
from .spool import Spool
from .sync import Syncer


async def login(cfg: Config, ledger: Ledger) -> int:
    from ring_doorbell import Auth, exceptions

    auth = Auth(USER_AGENT, hardware_id=ledger.stable_random("hardware_id"),
                token_updater=lambda t: save_token(cfg.token_path, t))
    try:
        user = input("Ring account email: ").strip()
        password = getpass.getpass("Ring password: ")
        try:
            await auth.async_fetch_token(user, password)
        except exceptions.Requires2FAError:
            await auth.async_fetch_token(user, password, input("2FA code: ").strip())
    except exceptions.RingError as exc:
        print(f"login failed: {type(exc).__name__}", file=sys.stderr)
        return 1
    finally:
        await auth.async_close()
    print(f"token stored with mode 0600 in {cfg.token_path}")
    return 0


async def run(cfg: Config, ledger: Ledger, once: bool) -> int:
    spool = Spool(cfg.spool_dir)
    log = logging.getLogger("hm_ring")
    while True:
        status, client = "auth_required", None
        try:
            client = RingClient(cfg.token_path, ledger.stable_random("hardware_id"))
            status = await Syncer(cfg, client, ledger, spool).run_once()
        except AuthRequired:
            ledger.set_meta("status", status)
        except ProviderError as exc:
            status = "degraded"
            ledger.set_meta("status", status)
            log.warning("cycle failed: %s", exc)
        finally:
            if client:
                await client.close()
        log.info("cycle status=%s", status)
        if once:
            return 0 if status in ("ok", "disabled", "no_cameras_allowed") else 1
        await asyncio.sleep(cfg.poll_interval_s * random.uniform(0.9, 1.1))


def status(cfg: Config, ledger: Ledger) -> int:
    rows = ledger.db.execute("SELECT * FROM cameras").fetchall()
    print(json.dumps({
        "status": ledger.meta("status", "never_run"),
        "disabled": cfg.kill_switch.exists(),
        "token_present": cfg.token_path.is_file(),
        "last_cycle_at": ledger.meta("last_cycle_at"),
        "blocked": ledger.meta("blocked") or None,
        "free_bytes": Spool(cfg.spool_dir).free_bytes(),
        "allowed_cameras": list(cfg.cameras),
        "events": ledger.counts(),
        "cameras": [dict(r) for r in rows],
    }, indent=2))
    return 0


async def list_cameras(cfg: Config, ledger: Ledger) -> int:
    client = RingClient(cfg.token_path, ledger.stable_random("hardware_id"))
    try:
        for cam in await client.cameras():
            allowed = "allowed" if cam.ref in cfg.cameras else "not allowed"
            print(f"{cam.ref}\t{cam.name}\tsubscription={cam.has_subscription}\t{allowed}")
    finally:
        await client.close()
    return 0


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="hm-ring", description=__doc__)
    ap.add_argument("--config", default=os.environ.get("HM_RING_CONFIG"),
                    help="TOML file (or HM_RING_CONFIG)")
    sub = ap.add_subparsers(dest="command", required=True)
    sub.add_parser("login")
    sub.add_parser("cameras")
    sub.add_parser("status")
    sub.add_parser("disable")
    sub.add_parser("serve")
    sub.add_parser("enable")
    sub.add_parser("run").add_argument("--once", action="store_true")
    args = ap.parse_args(argv)
    if not args.config:
        ap.error("--config or HM_RING_CONFIG is required")
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s %(message)s")
    # Third-party debug logs can carry tokens and signed URLs.
    for noisy in ("ring_doorbell", "aiohttp", "oauthlib", "requests_oauthlib"):
        logging.getLogger(noisy).setLevel(logging.CRITICAL)
    cfg = Config.load(args.config)
    cfg.ensure_dirs()
    ledger = Ledger(cfg.ledger_path)
    try:
        match args.command:
            case "serve":
                return asyncio.run(serve(cfg, ledger))
            case "login":
                return asyncio.run(login(cfg, ledger))
            case "cameras":
                return asyncio.run(list_cameras(cfg, ledger))
            case "status":
                return status(cfg, ledger)
            case "disable":
                cfg.kill_switch.touch()
                return 0
            case "enable":
                cfg.kill_switch.unlink(missing_ok=True)
                return 0
            case "run":
                return asyncio.run(run(cfg, ledger, args.once))
    except ProviderError as exc:
        print(f"provider error: {exc}", file=sys.stderr)
        return 1
    finally:
        ledger.close()
    return 2


if __name__ == "__main__":
    sys.exit(main())
