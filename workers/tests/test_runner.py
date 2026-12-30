import json
import sys
import threading
import time

import httpx
import pytest

from hm_workers import models
from hm_workers.client import JobClient
from hm_workers.compute import Busy, Grant, NoneCoordinator, Unavailable
from hm_workers.executor import Cancelled, Crashed, Executor
from hm_workers.runner import Runner, Settings, follow_choice

SLEEPER = [sys.executable, "-c", "import sys,time; sys.stdin.readline(); time.sleep(60)"]


class Core:
    """In-memory stand-in for the job protocol."""

    def __init__(self, media: bytes, processor="probe", jobs=1, lease=60.0):
        self.media, self.calls, self.uploads = media, [], {}
        self.heartbeat_status = 200
        self.choice: dict[str, str] = {}
        self.complete_statuses: list[int] = []
        self.queue = [{"id": f"j{i}", "generation": 1, "processor": processor, "version": "1",
                       "model_rev": "", "asset_id": "a", "lease_seconds": lease, "params": {},
                       "inputs": []} for i in range(jobs)]

    def __call__(self, request: httpx.Request) -> httpx.Response:
        assert request.headers["authorization"] == "Bearer secret"
        parts = request.url.path.split("/")[3:]
        if parts == ["models"]:
            return httpx.Response(200, json=self.choice)
        self.calls.append(parts)
        if parts == ["jobs", "claim"]:
            if not self.queue:
                return httpx.Response(204)
            return httpx.Response(200, json={"job": self.queue.pop(0)})
        _, job_id, action, *rest = parts
        if action == "input":
            return httpx.Response(200, content=self.media)
        if action == "artifacts":
            self.uploads[rest[0]] = request.read()
            return httpx.Response(201, json={"sha256": "x"})
        body = json.loads(request.read())
        assert body["generation"] == 1
        self.calls[-1] = [*parts, body]
        if action == "heartbeat":
            return httpx.Response(self.heartbeat_status, json={"lease_seconds": 0.3})
        if action == "complete" and self.complete_statuses:
            return httpx.Response(self.complete_statuses.pop(0))
        return httpx.Response(200)

    def actions(self, name):
        return [c for c in self.calls if len(c) > 2 and c[2] == name]


def make_runner(core, coordinator=None, executor=Executor, **settings):
    client = JobClient("http://core", "secret", transport=httpx.MockTransport(core),
                       retry_delay=0)
    return Runner(client, coordinator or NoneCoordinator(), Settings(**settings),
                  [{"name": "perceive", "version": "1", "model_rev": ""}], executor)


def test_probe_job_end_to_end_with_real_child(video):
    core = Core(video.read_bytes(), jobs=2)
    runner = make_runner(core)
    assert runner.cycle() and runner.cycle() and not runner.cycle()
    runner.close()
    done = core.actions("complete")
    assert len(done) == 2 and done[0][3]["result"]["browser_playable"]
    assert core.uploads["thumbnail.jpg"][:2] == b"\xff\xd8"
    assert not core.actions("fail")


def test_bad_media_is_reported_as_bad_input():
    core = Core(b"garbage")
    runner = make_runner(core)
    runner.cycle()
    runner.close()
    assert core.actions("fail")[0][3]["class"] == "bad_input"


def test_complete_is_retried_and_stale_is_discarded(video):
    core = Core(video.read_bytes())
    core.complete_statuses = [503, 409]
    runner = make_runner(core)
    runner.cycle()
    runner.close()
    assert len(core.actions("complete")) == 2 and not core.actions("fail")


def test_invalid_result_is_failed_as_bug(video):
    core = Core(video.read_bytes())
    core.complete_statuses = [422]
    runner = make_runner(core)
    runner.cycle()
    runner.close()
    assert core.actions("fail")[0][3]["class"] == "bug"


def test_heartbeat_409_kills_child_and_publishes_nothing():
    core = Core(b"x", lease=0.3)
    core.heartbeat_status = 409
    runner = make_runner(core, executor=lambda env: Executor(env, SLEEPER))
    started = time.monotonic()
    runner.cycle()
    runner.close()
    assert time.monotonic() - started < 10
    assert not core.actions("complete") and not core.actions("fail")


class Coordinator:
    maps_devices = True

    def __init__(self, outcome):
        self.outcome, self.acquired, self.released = outcome, [], 0

    def acquire(self, resource, **kwargs):
        self.acquired.append((resource, kwargs))
        if isinstance(self.outcome, Exception):
            raise self.outcome
        owner = self

        class G(Grant):
            def release(self):
                owner.released += 1

        self.grant = G(dict(self.outcome))
        return self.grant


class Recording:
    def __init__(self, env):
        self.env, self.ran, self.stopped = env, 0, False

    def run(self, request, cancelled, timeout):
        self.ran += 1
        return {"artifacts": []}

    def stop(self):
        self.stopped = True


@pytest.mark.parametrize("error", [Busy("x"), Unavailable("x")])
def test_busy_releases_the_job_without_running_it(error):
    core = Core(b"x", processor="perceive")
    runner = make_runner(core, Coordinator(error), Recording, device="cuda")
    assert runner.cycle() is False  # caller backs off
    assert core.actions("release") and not core.actions("complete") and not core.actions("fail")


def test_one_lease_covers_a_batch_and_device_env_reaches_child():
    core = Core(b"x", processor="perceive", jobs=3)
    coordinator = Coordinator({"CUDA_VISIBLE_DEVICES": "1"})
    executors = []

    def factory(env):
        executors.append(Recording(env))
        return executors[-1]

    runner = make_runner(core, coordinator, factory, device="cuda")
    assert runner.cycle()
    assert len(coordinator.acquired) == 1 and coordinator.released == 1
    assert executors[0].ran == 3 and executors[0].stopped
    assert executors[0].env == {"CUDA_VISIBLE_DEVICES": "1", "HM_DEVICE": "cuda"}


def test_grant_without_device_mapping_is_not_used():
    core = Core(b"x", processor="perceive")
    coordinator = Coordinator({})
    runner = make_runner(core, coordinator, Recording, device="cuda")
    assert runner.cycle() is False
    assert coordinator.released == 1 and core.actions("release")


def test_lost_lease_kills_child_and_releases_job():
    core = Core(b"x", processor="perceive")
    coordinator = Coordinator({"CUDA_VISIBLE_DEVICES": "1"})
    runner = make_runner(core, coordinator, lambda env: Executor(env, SLEEPER), device="cuda")
    threading.Timer(0.5, lambda: coordinator.grant.lost.set()).start()
    runner.cycle()
    assert core.actions("release")[0][3]["reason"] == "compute lease lost"
    assert not core.actions("complete") and coordinator.released == 1


def test_child_has_no_core_token(monkeypatch):
    monkeypatch.setenv("HM_WORKER_TOKEN", "secret")
    code = ("import os,sys,json; sys.stdin.readline(); "
            "print(json.dumps({'ok':{'token':os.environ.get('HM_WORKER_TOKEN')}}), flush=True)")
    ex = Executor({}, [sys.executable, "-c", code])
    assert ex.run({}, lambda: False, 10) == {"token": None}
    ex.stop()


def test_executor_timeout_crash_and_cancel():
    ex = Executor({}, SLEEPER)
    with pytest.raises(Crashed) as timeout:
        ex.run({}, lambda: False, 0.3)
    assert timeout.value.error_class == "resource"
    with pytest.raises(Cancelled):
        ex.run({}, lambda: True, 10)
    dead = Executor({}, [sys.executable, "-c", "raise SystemExit(3)"])
    with pytest.raises(Crashed):
        dead.run({}, lambda: False, 10)


def test_the_chosen_model_is_followed_and_dropped(monkeypatch):
    monkeypatch.delenv("HM_SPEECH_MODEL", raising=False)
    monkeypatch.setenv("HM_DETECTOR_MODEL", "detector-rfdetr-nano")
    defaults = {"detector": "detector-rfdetr-nano", "speech": None}
    follow_choice({"detector": "detector-dfine-s", "speech": "speech-whisper-turbo"}, defaults)
    assert models.selected("detector") == "detector-dfine-s"
    assert models.selected("speech") == "speech-whisper-turbo"
    # Nothing chosen any more, or nonsense: back to what the operator set.
    follow_choice({"speech": "../etc"}, defaults)
    assert models.selected("detector") == "detector-rfdetr-nano"
    assert models.selected("speech") == "speech-whisper-small"


def test_gpu_work_is_batched_but_cpu_work_is_not():
    core = Core(b"x", processor="perceive", jobs=1)
    offered = []
    handle = core.__call__

    def watching(request):
        if request.url.path.endswith("/claim"):
            offered.append({c["name"] for c in json.loads(request.read())["processors"]})
        return handle(request)

    class Done:
        def __init__(self, env):
            pass

        def run(self, *args):
            return {}

        def stop(self):
            pass

    client = JobClient("http://core", "secret", transport=httpx.MockTransport(watching),
                       retry_delay=0)
    capabilities = [{"name": n, "version": "1", "model_rev": ""} for n in ("probe", "perceive")]
    runner = Runner(client, Coordinator({"CUDA_VISIBLE_DEVICES": "0"}),
                    Settings(device="cuda", gpu_batch_s=1800), capabilities, Done)
    assert runner.cycle()
    assert not runner.cycle()
    assert offered == [{"probe", "perceive"}, {"perceive"}, {"probe"}]


def test_parallel_jobs_share_one_gpu_lease():
    core = Core(b"x", processor="perceive", jobs=3)
    together = threading.Barrier(3, timeout=20)
    stopped = []

    class Meeting:
        def __init__(self, env):
            pass

        def run(self, *args):
            together.wait()  # only passes if all three run at once
            return {}

        def stop(self):
            stopped.append(self)

    coordinator = Coordinator({"CUDA_VISIBLE_DEVICES": "0"})
    runner = make_runner(core, coordinator, Meeting, device="cuda", gpu_parallel=3)
    assert runner.cycle()
    assert len(core.actions("complete")) == 3 and len(stopped) == 3
    assert len(coordinator.acquired) == 1 and coordinator.released == 1
