"""Worker loop. Environment: see workers/README.md."""

from __future__ import annotations

import argparse
import logging
import os
import re
import signal
import tempfile
import threading
import time
from dataclasses import dataclass
from pathlib import Path

from . import models
from .client import CoreUnavailable, Job, JobClient, Rejected, Stale
from .compute import Busy, Grant, Unavailable, make_coordinator
from .executor import Cancelled, Crashed, Executor, Unsafe

log = logging.getLogger("hm_worker")

ARTIFACT_NAME = re.compile(r"[A-Za-z0-9_.-]{1,80}")
GPU_PROCESSORS = ("perceive", "transcribe", "identify")


@dataclass
class Settings:
    device: str = "cpu"
    processors: tuple[str, ...] = ("probe", "perceive", "identify", "transcribe")
    gpu_resource: str = "gpu1"
    gpu_wait_s: float = 60
    max_hold_s: float = 300
    gpu_batch_s: float = 0  # start GPU batches at most this often; 0: as jobs arrive
    gpu_parallel: int = 1  # jobs run side by side under one GPU lease
    job_timeout_s: float = 1800
    idle_s: float = 5
    work_dir: str | None = None

    @classmethod
    def from_env(cls, env=os.environ) -> Settings:
        s = cls()
        s.device = env.get("HM_DEVICE", s.device)
        if s.device not in ("cpu", "cuda"):
            raise ValueError("HM_DEVICE must be cpu or cuda")
        if env.get("HM_PROCESSORS"):
            s.processors = tuple(p.strip() for p in env["HM_PROCESSORS"].split(",") if p.strip())
        s.gpu_resource = env.get("HM_GPU_RESOURCE", s.gpu_resource)
        for name in ("gpu_wait_s", "max_hold_s", "gpu_batch_s", "job_timeout_s", "idle_s"):
            setattr(s, name, float(env.get(f"HM_{name.upper()}", getattr(s, name))))
        s.gpu_parallel = max(1, int(env.get("HM_GPU_PARALLEL", s.gpu_parallel)))
        s.work_dir = env.get("HM_WORK_DIR")
        return s


def advertised(processors) -> list[dict]:
    """Only processors whose pinned models are installed and intact."""
    out = []
    for name in processors:
        if name not in models.PROCESSOR_MODELS:
            raise ValueError(f"unknown processor: {name}")
        needed = [models.selected(m) for m in models.PROCESSOR_MODELS[name]]
        if any(models.verify(m) for m in needed):
            log.warning("processor %s disabled: model missing or corrupt", name)
            continue
        out.append({"name": name, "version": models.PROCESSOR_VERSIONS[name],
                    "model_rev": models.model_rev(name)})
    return out


class Heartbeat:
    def __init__(self, client: JobClient, job: Job):
        self.client, self.job = client, job
        self.stale = threading.Event()
        self.gave_up = False  # stale because the core stopped answering
        self._done = threading.Event()
        self._thread = threading.Thread(target=self._run, daemon=True)

    def _run(self):
        lease, last_ok = self.job.lease_seconds, time.monotonic()
        while not self._done.wait(max(lease / 3, 0.05)):
            try:
                lease = self.client.heartbeat(self.job)
                last_ok = time.monotonic()
            except Stale:
                self.stale.set()
                return
            except (CoreUnavailable, Rejected):
                if time.monotonic() - last_ok > lease:  # our lease has certainly expired
                    self.gave_up = True
                    self.stale.set()
                    return

    def __enter__(self):
        self._thread.start()
        return self

    def __exit__(self, *exc):
        self._done.set()
        self._thread.join(timeout=70)


def follow_choice(choice: dict[str, str], defaults: dict[str, str | None]) -> None:
    """Point HM_*_MODEL at the chosen models, or back at what the operator set."""
    for role, initial in defaults.items():
        name = choice.get(role)
        # Only pinned models of that role; anything else is ignored.
        if name and name.startswith(f"{role}-") and name in models.load_lock():
            os.environ[f"HM_{role.upper()}_MODEL"] = name
        elif initial is None:
            os.environ.pop(f"HM_{role.upper()}_MODEL", None)
        else:
            os.environ[f"HM_{role.upper()}_MODEL"] = initial


class Runner:
    def __init__(self, client: JobClient, coordinator, settings: Settings,
                 capabilities: list[dict], executor_factory=Executor):
        self.client, self.coordinator, self.settings = client, coordinator, settings
        self.capabilities = capabilities
        self.executor_factory = executor_factory
        self.stopping = threading.Event()
        self.unsafe = False
        self._cpu_executor = None
        self._gpu_after = float("-inf")
        self._core_lost = False
        self._choice: dict[str, str] = {}
        self._asked = float("-inf")
        self._initial = {r: os.environ.get(f"HM_{r.upper()}_MODEL") for r in ("detector", "speech")}

    def _uses_gpu(self, job: Job) -> bool:
        return self.settings.device == "cuda" and job.processor in GPU_PROCESSORS

    def close(self) -> None:
        if self._cpu_executor:
            self._cpu_executor.stop()
            self._cpu_executor = None

    def cycle(self) -> bool:
        """Claim and run work. False means the caller should back off."""
        if self.unsafe:
            return False
        self._follow_models()
        offered = self.capabilities
        if self.settings.device == "cuda" and time.monotonic() < self._gpu_after:
            # Between batches GPU work collects in the queue; the rest goes on.
            offered = [c for c in offered if c["name"] not in GPU_PROCESSORS]
            if not offered:
                return False
        job = self.client.claim(offered)
        if job is None:
            return False
        try:
            if self._uses_gpu(job):
                return self._gpu_burst(job)
            if self._cpu_executor is None:
                self._cpu_executor = self.executor_factory({"HM_DEVICE": "cpu"})
            self._execute(job, self._cpu_executor, Grant())
        except Unsafe:
            self.unsafe = True
            log.critical("unsafe state: a processor child could not be stopped")
        return True

    def _follow_models(self) -> None:
        """Reload when the models chosen in the web app change."""
        if time.monotonic() - self._asked < 15:
            return
        self._asked = time.monotonic()
        choice = self.client.model_choice()
        if choice == self._choice:
            return
        self._choice = choice
        follow_choice(choice, self._initial)
        self.close()  # the child holds the old models
        self.capabilities = advertised(self.settings.processors)
        log.info("models changed")

    def _gpu_burst(self, job: Job) -> bool:
        """One lease covers a bounded batch; the child exits before the lease is released."""
        try:
            with Heartbeat(self.client, job):
                grant = self.coordinator.acquire(
                    self.settings.gpu_resource, wait_s=self.settings.gpu_wait_s,
                    priority="low", ttl_s=self.settings.max_hold_s)
        except (Busy, Unavailable) as exc:
            log.info("job waiting for compute: %s", exc)
            self.client.release(job, "compute busy" if isinstance(exc, Busy)
                                else "compute coordinator unavailable")
            return False
        env = {**grant.env, "HM_DEVICE": "cuda"}
        if self.coordinator.maps_devices and "CUDA_VISIBLE_DEVICES" not in env:
            grant.release()
            self.client.release(job, "coordinator grant has no device mapping")
            return False
        self._core_lost = False
        started = time.monotonic()
        deadline = started + self.settings.max_hold_s
        gpu_capabilities = [c for c in self.capabilities if c["name"] in GPU_PROCESSORS]
        executors, failures = [], []

        def lane(job: Job | None, first: bool) -> None:
            """One processor child, taking jobs for as long as the batch lasts."""
            try:
                executor = self.executor_factory(env)
                executors.append(executor)
                if not first:
                    job = self.client.claim(gpu_capabilities)
                while job is not None:
                    self._execute(job, executor, grant)
                    # A core that does not answer is not waited for while holding the GPU.
                    if grant.lost.is_set() or self.stopping.is_set() or self._core_lost \
                            or failures or time.monotonic() >= deadline:
                        break
                    job = self.client.claim(gpu_capabilities)
                    # Caught up. A batch cut short, or work on hold, goes on at once.
                    if job is None and not self.client.held:
                        self._gpu_after = started + self.settings.gpu_batch_s
            except BaseException as exc:  # raised again once every child has stopped
                failures.append(exc)

        others = [threading.Thread(target=lane, args=(None, False))
                  for _ in range(self.settings.gpu_parallel - 1)]
        for thread in others:
            thread.start()
        lane(job, True)
        for thread in others:
            thread.join()
        for executor in executors:
            executor.stop()  # free GPU memory first; Unsafe keeps the lease until we exit
        if any(isinstance(f, Unsafe) for f in failures):
            raise next(f for f in failures if isinstance(f, Unsafe))
        grant.release()
        if failures:
            raise failures[0]
        return True

    def _execute(self, job: Job, executor: Executor, grant: Grant) -> None:
        with tempfile.TemporaryDirectory(dir=self.settings.work_dir, prefix="hm-job-") as tmp:
            work = Path(tmp)
            out = work / "out"
            out.mkdir()
            try:
                with Heartbeat(self.client, job) as beat:
                    def cancelled():
                        return beat.stale.is_set() or grant.lost.is_set() \
                            or self.stopping.is_set()

                    media = work / "media"
                    self.client.download(job, "media", media)
                    result = executor.run(
                        {"processor": job.processor, "params": job.params,
                         "media": str(media), "out": str(out)},
                        cancelled, self.settings.job_timeout_s)
                    if cancelled():
                        raise Cancelled()
                    for artifact in result.get("artifacts", []):
                        name = artifact["name"]
                        if not ARTIFACT_NAME.fullmatch(name) or name.startswith("."):
                            raise Crashed("bug", "invalid artifact name")
                        self.client.upload(job, name, out / name)
                    self.client.complete(job, result)
                log.info("job %s %s done", job.id, job.processor)
            except Stale:
                self._core_lost = self._core_lost or beat.gave_up
                log.info("job %s superseded; result discarded", job.id)
            except Cancelled:
                if grant.lost.is_set():
                    self._release(job, "compute lease lost")
                elif self.stopping.is_set():
                    self._release(job, "worker stopping")
                else:
                    log.info("job %s cancelled by core", job.id)
            except Crashed as exc:
                log.warning("job %s failed class=%s %s", job.id, exc.error_class, exc.message)
                self._fail(job, exc.error_class, exc.message)
            except Rejected:
                self._fail(job, "bug", "result rejected by core")
            except CoreUnavailable:
                self._core_lost = True
                log.warning("job %s: core unavailable; the job lease will expire", job.id)
            except OSError as exc:
                self._fail(job, "transient", f"OSError errno={exc.errno}")

    def _fail(self, job, error_class, message):
        try:
            self.client.fail(job, error_class, message)
        except (Stale, CoreUnavailable, Rejected):
            pass

    def _release(self, job, reason):
        try:
            self.client.release(job, reason)
        except (Stale, CoreUnavailable, Rejected):
            pass

    def serve(self) -> None:
        delay = self.settings.idle_s
        while not self.stopping.is_set():
            try:
                busy = self.cycle()
                delay = self.settings.idle_s
            except (CoreUnavailable, Stale, Rejected) as exc:
                log.warning("core: %s", type(exc).__name__)
                busy, delay = False, min(delay * 2, 60)
            if not busy:
                self.stopping.wait(delay)
        self.close()


def read_token(env=os.environ) -> str:
    if env.get("HM_WORKER_TOKEN_FILE"):
        return Path(env["HM_WORKER_TOKEN_FILE"]).read_text().strip()
    if env.get("HM_WORKER_TOKEN"):
        return env["HM_WORKER_TOKEN"]
    raise SystemExit("set HM_WORKER_TOKEN_FILE or HM_WORKER_TOKEN")


def main(argv: list[str] | None = None) -> int:
    argparse.ArgumentParser(prog="hm-worker", description=__doc__).parse_args(argv)
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s %(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)
    settings = Settings.from_env()
    client = JobClient(os.environ.get("HM_CORE_URL", "http://127.0.0.1:8490"), read_token())
    coordinator = make_coordinator(
        os.environ.get("HM_COORDINATOR", "none"),
        os.environ.get("HM_COORDINATOR_URL", "http://127.0.0.1:17420"),
        os.environ.get("HM_COORDINATOR_OWNER", "hearthmind"))
    capabilities = advertised(settings.processors)
    if not capabilities:
        raise SystemExit("no processor is usable; run: hm-models fetch")
    runner = Runner(client, coordinator, settings, capabilities)
    for signum in (signal.SIGTERM, signal.SIGINT):
        signal.signal(signum, lambda *_: runner.stopping.set())
    runner.serve()
    return 0
