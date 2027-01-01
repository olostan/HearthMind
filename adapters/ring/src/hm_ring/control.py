"""`hm-ring serve`: a loopback control interface so the core's web app can set up Ring,
plus the download loop. The Ring token stays here; the core never sees it.

Downloads happen when asked for, or periodically once automatic mode is switched on.
Request bodies (they carry the Ring password at login) are never logged."""

from __future__ import annotations

import asyncio
import hmac
import logging
import random
import re

from aiohttp import web

from .client import USER_AGENT, AuthRequired, ProviderError, RingClient, save_token
from .config import Config
from .fsutil import write_json
from .ledger import Ledger
from .spool import Spool, now_rfc3339
from .sync import Syncer

log = logging.getLogger("hm_ring")
CAMERA_REF = re.compile(r"[A-Za-z0-9_-]{1,64}")


async def fetch_token(cfg: Config, ledger: Ledger, email: str, password: str, code: str) -> str:
    """"ok", "need_code" (Ring has sent one) or "failed"."""
    from ring_doorbell import Auth, exceptions

    auth = Auth(USER_AGENT, hardware_id=ledger.stable_random("hardware_id"),
                token_updater=lambda t: save_token(cfg.token_path, t))
    try:
        await auth.async_fetch_token(email, password, code or None)
    except exceptions.Requires2FAError:
        return "need_code"
    except exceptions.RingError as exc:
        log.warning("login failed: %s", type(exc).__name__)
        return "failed"
    finally:
        await auth.async_close()
    return "ok"


class Control:
    def __init__(self, cfg: Config, ledger: Ledger, token: str,
                 client_factory=RingClient, login=fetch_token):
        self.cfg, self.ledger, self.token = cfg, ledger, token
        self.client_factory, self.login_fn = client_factory, login
        self.wake = asyncio.Event()
        self.syncing = False

    def _client(self):
        return self.client_factory(self.cfg.token_path, self.ledger.stable_random("hardware_id"))

    def app(self) -> web.Application:
        app = web.Application(middlewares=[self._authorise], client_max_size=64 * 1024)
        app.add_routes([
            web.get("/status", self.status),
            web.post("/login", self.login),
            web.get("/cameras", self.cameras),
            web.put("/cameras", self.allow),
            web.put("/auto", self.auto),
            web.put("/days", self.days),
            web.post("/sync", self.sync),
        ])
        return app

    @web.middleware
    async def _authorise(self, request, handler):
        sent = request.headers.get("Authorization", "")
        if not hmac.compare_digest(sent.encode(), f"Bearer {self.token}".encode()):
            raise web.HTTPUnauthorized()
        return await handler(request)

    def _waiting(self) -> int:
        """Recordings listed inside the download window and not yet fetched."""
        since = Syncer(self.cfg, None, self.ledger, None).since()
        return sum(r["camera_ref"] in self.cfg.cameras and (r["start"] or since) >= since
                   for r in self.ledger.by_state("DISCOVERED", "DOWNLOADING"))

    async def status(self, _):
        return web.json_response({
            "days": self.cfg.download_days,
            "batch": self.cfg.max_downloads_per_cycle,
            "waiting": self._waiting(),
            "authenticated": self.cfg.token_path.is_file()
            and self.ledger.meta("status") != "auth_required",
            "status": self.ledger.meta("status", "never_run"),
            "syncing": self.syncing or self.wake.is_set(),
            "auto": self.cfg.auto_flag.exists(),
            "disabled": self.cfg.kill_switch.exists(),
            "blocked": self.ledger.meta("blocked") or "",
            "last_cycle_at": self.ledger.meta("last_cycle_at") or "",
            "allowed": list(self.cfg.cameras),
            "events": self.ledger.counts(),
        })

    async def login(self, request):
        body = await request.json()
        result = await self.login_fn(
            self.cfg, self.ledger, str(body.get("email", "")), str(body.get("password", "")),
            str(body.get("code", "")))
        if result == "ok":
            self.ledger.set_meta("status", "never_run")
        return web.json_response({"result": result})

    async def cameras(self, _):
        client = None
        try:
            client = self._client()
            found = await client.cameras()
        except AuthRequired:
            return web.json_response({"error": "auth_required"}, status=409)
        except ProviderError as exc:
            return web.json_response({"error": str(exc)}, status=502)
        finally:
            if client:
                await client.close()
        return web.json_response({"cameras": [
            {"ref": c.ref, "name": c.name, "has_subscription": c.has_subscription} for c in found]})

    async def allow(self, request):
        refs = (await request.json()).get("cameras")
        if not isinstance(refs, list) or not all(
                isinstance(r, str) and CAMERA_REF.fullmatch(r) for r in refs):
            raise web.HTTPUnprocessableEntity()
        write_json(self.cfg.allowlist_path, refs, mode=0o600)
        self.cfg.cameras = tuple(refs)
        return web.json_response({})

    async def auto(self, request):
        if (await request.json()).get("auto") is True:
            # "Automatic" means from now on: it must not start on the backlog.
            if not self.cfg.auto_flag.exists():
                write_json(self.cfg.new_only_path, now_rfc3339(), mode=0o600)
            self.cfg.auto_flag.touch()
            self.wake.set()
        else:
            self.cfg.auto_flag.unlink(missing_ok=True)
        return web.json_response({})

    async def days(self, request):
        days = (await request.json()).get("days")
        if type(days) is not int or not 0 <= days <= 3650:
            raise web.HTTPUnprocessableEntity()
        write_json(self.cfg.days_path, days, mode=0o600)
        # Choosing a window is asking for what is in it, including older recordings.
        self.cfg.new_only_path.unlink(missing_ok=True)
        self.cfg.download_days = days
        return web.json_response({})

    async def sync(self, _):
        self.wake.set()
        return web.json_response({})

    async def cycle(self) -> str:
        status, client = "auth_required", None
        self.syncing = True
        try:
            client = self._client()
            spool = Spool(self.cfg.spool_dir)
            status = await Syncer(self.cfg, client, self.ledger, spool).run_once()
        except AuthRequired:
            self.ledger.set_meta("status", status)
        except ProviderError as exc:
            status = "degraded"
            self.ledger.set_meta("status", status)
            log.warning("cycle failed: %s", exc)
        finally:
            self.syncing = False
            if client:
                await client.close()
        log.info("cycle status=%s", status)
        return status

    async def loop(self) -> None:
        while True:
            wait = self.cfg.poll_interval_s * random.uniform(0.9, 1.1)
            try:
                timeout = wait if self.cfg.auto_flag.exists() else None
                await asyncio.wait_for(self.wake.wait(), timeout)
            except TimeoutError:
                pass
            self.wake.clear()
            try:
                await self.cycle()
            except Exception as exc:  # the interface must stay up; details may hold paths
                log.error("cycle crashed: %s", type(exc).__name__)


async def serve(cfg: Config, ledger: Ledger) -> int:
    token = cfg.control_token_file.read_text().strip() if cfg.control_token_file else ""
    if len(token) < 32:
        log.error("control_token_file is missing or too short")
        return 1
    control = Control(cfg, ledger, token)
    runner = web.AppRunner(control.app(), access_log=None)
    await runner.setup()
    await web.TCPSite(runner, "127.0.0.1", cfg.control_port).start()
    if cfg.auto_flag.exists():
        control.wake.set()
    try:
        await control.loop()
    finally:
        await runner.cleanup()
    return 0
