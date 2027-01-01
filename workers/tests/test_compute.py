import json
import os
import shutil
import socket
import subprocess
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest

from hm_workers.compute import Busy, LeasedCoordinator, NoneCoordinator, Unavailable

RLEASE_SRC = Path(os.environ.get("RLEASE_SRC", Path.home() / "code" / "resource-leased"))
USER_DAEMON_PORT = 17420


def wait_for(predicate, timeout=5):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return True
        time.sleep(0.02)
    return False


@pytest.fixture
def fake():
    script = {"status": 200, "lines": [], "drop": threading.Event(), "body": None,
              "closed": threading.Event()}

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def do_POST(self):
            script["body"] = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            self.send_response(script["status"])
            self.send_header("Content-Type", "application/x-ndjson")
            self.end_headers()
            for line in script["lines"]:
                self.wfile.write(json.dumps(line).encode() + b"\n")
                self.wfile.flush()
            if script["lines"] and script["lines"][-1].get("acquired"):
                self.connection.settimeout(0.02)
                while not script["drop"].is_set():
                    try:
                        if not self.connection.recv(1):
                            script["closed"].set()
                            return
                    except TimeoutError:
                        pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    yield script, f"http://127.0.0.1:{server.server_port}"
    script["drop"].set()
    server.shutdown()


GRANT = {"acquired": True, "lease": {"lease_id": "x"},
         "env": {"CUDA_VISIBLE_DEVICES": "1", "LD_PRELOAD": "/evil.so"}}


def test_grant_after_queue_filters_env_and_releases_by_closing(fake):
    script, url = fake
    script["lines"] = [{"queued": True, "position": 1}, GRANT]
    grant = LeasedCoordinator(url).acquire("gpu1", wait_s=5)
    assert grant.env == {"CUDA_VISIBLE_DEVICES": "1"}
    assert script["body"]["hold_connection"] and script["body"]["wait"] == "5s"
    assert not grant.lost.is_set()
    grant.release()
    assert script["closed"].wait(5) and not grant.lost.is_set()


def test_dropped_stream_marks_lease_lost(fake):
    script, url = fake
    script["lines"] = [GRANT]
    grant = LeasedCoordinator(url).acquire("gpu1")
    script["drop"].set()  # daemon goes away
    assert grant.lost.wait(5)
    grant.release()


@pytest.mark.parametrize("status,line,expected", [
    (409, {"error": "busy"}, Busy),
    (200, {"error": "busy"}, Busy),
    (502, {"error": "unload_failed"}, Unavailable),
    (404, {"error": "unknown_resource"}, Unavailable),
])
def test_refusals(fake, status, line, expected):
    script, url = fake
    script["status"], script["lines"] = status, [line]
    with pytest.raises(expected):
        LeasedCoordinator(url).acquire("gpu1")


def test_unreachable_fails_closed():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    with pytest.raises(Unavailable):
        LeasedCoordinator(f"http://127.0.0.1:{port}").acquire("gpu1")


def test_remote_coordinator_is_refused():
    with pytest.raises(Unavailable):
        LeasedCoordinator("http://10.0.0.5:17420")


def test_none_coordinator_bounds_local_capacity():
    c = NoneCoordinator()
    first = c.acquire("gpu")
    with pytest.raises(Busy):
        c.acquire("gpu", wait_s=0.01)
    first.release()
    first.release()
    c.acquire("gpu").release()


# -- contract tests against a private, real resource-leased daemon ----------------

@pytest.fixture(scope="module")
def binary(tmp_path_factory):
    if not (RLEASE_SRC / "go.mod").is_file() or not shutil.which("go"):
        pytest.skip("resource-leased source or go toolchain not available")
    target = tmp_path_factory.mktemp("rl-bin") / "resource-leased"
    subprocess.run(["go", "build", "-o", str(target), "./cmd/resource-leased"],
                   cwd=RLEASE_SRC, check=True)
    return target


@pytest.fixture
def daemon(binary, tmp_path):
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    assert port != USER_DAEMON_PORT
    sock = Path("/tmp") / f"hm-rl-test-{os.getpid()}-{port}.sock"
    config = tmp_path / "config.yaml"
    config.write_text(
        f'http: "127.0.0.1:{port}"\nsocket: "{sock}"\nhistory_file: ""\nresources:\n'
        '  gpu1:\n    env: {CUDA_VISIBLE_DEVICES: "1"}\n')
    env = {**os.environ, "XDG_STATE_HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path)}
    processes = []

    def start():
        p = subprocess.Popen([str(binary), "daemon", "--config", str(config)], env=env,
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        processes.append(p)

        def up():
            try:
                socket.create_connection(("127.0.0.1", port), 0.1).close()
                return True
            except OSError:
                return False

        assert wait_for(up), "test daemon did not start"
        return p

    start()
    yield f"http://127.0.0.1:{port}", f"unix:{sock}", start, processes
    for p in processes:
        p.kill()
        p.wait()
    sock.unlink(missing_ok=True)


def test_real_daemon_grant_busy_release(daemon):
    url, unix, _, _ = daemon
    c = LeasedCoordinator(url, owner="hm-test")
    first = c.acquire("gpu1")
    assert first.env["CUDA_VISIBLE_DEVICES"] == "1"
    with pytest.raises(Busy):
        c.acquire("gpu1")
    with pytest.raises(Busy):
        c.acquire("gpu1", wait_s=1)
    first.release()
    second = LeasedCoordinator(unix).acquire("gpu1", wait_s=5)
    second.release()
    with pytest.raises(Unavailable):
        c.acquire("nope")


def test_real_daemon_queued_waiter_gets_grant(daemon):
    url = daemon[0]
    c = LeasedCoordinator(url)
    first = c.acquire("gpu1")
    threading.Timer(0.5, first.release).start()
    started = time.monotonic()
    second = c.acquire("gpu1", wait_s=10, priority="high")
    assert time.monotonic() - started > 0.3
    second.release()


def test_real_daemon_death_is_lease_loss_and_restart_forgets(daemon):
    url, _, start, processes = daemon
    c = LeasedCoordinator(url)
    grant = c.acquire("gpu1")
    processes[0].kill()
    processes[0].wait()
    assert grant.lost.wait(5)
    with pytest.raises(Unavailable):
        c.acquire("gpu1")
    start()
    # The restarted daemon has no memory of earlier holders: not a fence.
    c.acquire("gpu1").release()
