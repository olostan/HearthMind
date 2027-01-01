import asyncio

from aiohttp.test_utils import TestClient, TestServer

from hm_ring.client import AuthRequired, Camera
from hm_ring.config import Config
from hm_ring.control import Control
from hm_ring.ledger import Ledger
from hm_ring.sync import Syncer

AUTH = {"Authorization": "Bearer " + "t" * 40}


class FakeRing:
    def __init__(self, token_path, hardware_id):
        if not token_path.is_file():
            raise AuthRequired("no token")

    async def cameras(self):
        return [Camera("123", "Front", True)]

    async def history(self, *a):
        return []

    async def close(self):
        pass


async def fake_login(cfg, ledger, email, password, code):
    if code != "000000":
        return "need_code"
    cfg.token_path.write_text("{}")
    return "ok"


def test_setup_through_the_control_interface(tmp_path):
    config = tmp_path / "ring.toml"
    config.write_text(f'spool_dir = "{tmp_path}/spool"\nstate_dir = "{tmp_path}/state"\n'
                      "request_interval_s = 0\n")
    cfg = Config.load(config)
    cfg.ensure_dirs()
    ledger = Ledger(cfg.ledger_path)

    async def scenario():
        control = Control(cfg, ledger, "t" * 40, FakeRing, fake_login)
        async with TestClient(TestServer(control.app())) as http:
            assert (await http.get("/status")).status == 401
            assert (await http.get("/cameras", headers=AUTH)).status == 409
            body = {"email": "a@example.com", "password": "secret"}
            first = await (await http.post("/login", json=body, headers=AUTH)).json()
            assert first == {"result": "need_code"}
            body["code"] = "000000"
            second = await (await http.post("/login", json=body, headers=AUTH)).json()
            assert second == {"result": "ok"}
            found = await (await http.get("/cameras", headers=AUTH)).json()
            assert found["cameras"][0]["ref"] == "123"

            bad = await http.put("/cameras", json={"cameras": ["../x"]}, headers=AUTH)
            assert bad.status == 422 and cfg.cameras == ()
            await http.put("/cameras", json={"cameras": ["123"]}, headers=AUTH)
            # The choice survives a restart, and nothing downloads until asked.
            assert Config.load(config).cameras == ("123",)
            status = await (await http.get("/status", headers=AUTH)).json()
            assert status["authenticated"] and not status["auto"] and not status["syncing"]
            assert status["last_cycle_at"] == ""
            assert status["days"] == 3 and status["waiting"] == 0
            assert (await http.put("/days", json={"days": -1}, headers=AUTH)).status == 422
            await http.put("/days", json={"days": 7}, headers=AUTH)
            assert Config.load(config).download_days == 7
            syncer = Syncer(cfg, None, ledger, None)
            window = syncer.since()
            await http.put("/auto", json={"auto": True}, headers=AUTH)
            assert syncer.since() > window  # only what is recorded from now on
            await http.put("/days", json={"days": 7}, headers=AUTH)
            assert not cfg.new_only_path.exists()
            await http.put("/auto", json={"auto": False}, headers=AUTH)
            await http.post("/sync", headers=AUTH)
            assert control.wake.is_set()
            assert await control.cycle() == "ok"

    asyncio.run(scenario())
    ledger.close()
