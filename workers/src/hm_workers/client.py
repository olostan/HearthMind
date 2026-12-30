"""Job protocol client (schemas/CONTRACT.md section 2)."""

from __future__ import annotations

import time
from dataclasses import dataclass, field
from pathlib import Path

import httpx


class Stale(Exception):
    """409: this generation no longer owns the job. Stop and discard."""


class Rejected(Exception):
    """422: the core found the result invalid."""


class CoreUnavailable(Exception):
    pass


@dataclass
class Job:
    id: str
    generation: int
    processor: str
    version: str
    model_rev: str
    asset_id: str
    lease_seconds: float
    params: dict = field(default_factory=dict)
    inputs: list = field(default_factory=list)

    @classmethod
    def parse(cls, raw: dict) -> Job:
        return cls(**{k: raw[k] for k in cls.__dataclass_fields__ if k in raw})


class JobClient:
    def __init__(self, base_url: str, token: str, transport=None, retry_delay: float = 1.0):
        self.held = False  # the last claim found GPU work on hold
        self.retry_delay = retry_delay
        self.http = httpx.Client(
            base_url=base_url.rstrip("/"), timeout=60, transport=transport,
            headers={"Authorization": f"Bearer {token}"}, trust_env=False)

    def _send(self, method: str, path: str, attempts: int = 3, **kwargs) -> httpx.Response:
        for attempt in range(attempts):
            try:
                response = self.http.request(method, path, **kwargs)
                if response.status_code < 500:
                    break
            except httpx.TransportError:
                response = None
            if attempt < attempts - 1:
                time.sleep(self.retry_delay * 2**attempt)
        if response is None or response.status_code >= 500:
            raise CoreUnavailable(f"{method} {path.split('?')[0]} failed")
        if response.status_code == 409:
            raise Stale(path.split("?")[0])
        if response.status_code == 422:
            raise Rejected(response.text[:200])
        if response.status_code >= 400:
            raise CoreUnavailable(f"HTTP {response.status_code}")
        return response

    def model_choice(self) -> dict[str, str]:
        """Models an administrator picked in the web app; empty means the defaults."""
        response = self._send("GET", "/internal/v1/models")
        return response.json() if response.status_code == 200 else {}

    def claim(self, processors: list[dict]) -> Job | None:
        response = self._send("POST", "/internal/v1/jobs/claim", json={"processors": processors})
        self.held = bool(response.headers.get("x-hearthmind-held"))
        if response.status_code == 204:
            return None
        return Job.parse(response.json()["job"])

    def download(self, job: Job, name: str, target: Path) -> None:
        url = f"/internal/v1/jobs/{job.id}/input/{name}?generation={job.generation}"
        try:
            with self.http.stream("GET", url) as response:
                if response.status_code == 409:
                    raise Stale(job.id)
                if response.status_code != 200:
                    raise CoreUnavailable(f"input HTTP {response.status_code}")
                with target.open("wb") as out:
                    for chunk in response.iter_bytes(1 << 20):
                        out.write(chunk)
        except httpx.TransportError:
            raise CoreUnavailable("input download failed") from None

    def upload(self, job: Job, name: str, path: Path) -> None:
        url = f"/internal/v1/jobs/{job.id}/artifacts/{name}?generation={job.generation}"
        self._send("PUT", url, content=path.read_bytes())

    def heartbeat(self, job: Job) -> float:
        response = self._send("POST", f"/internal/v1/jobs/{job.id}/heartbeat", attempts=1,
                              json={"generation": job.generation})
        return float(response.json().get("lease_seconds", job.lease_seconds))

    def complete(self, job: Job, result: dict) -> None:
        # Safe to retry: completion is idempotent per generation in the core.
        self._send("POST", f"/internal/v1/jobs/{job.id}/complete", attempts=5,
                   json={"generation": job.generation, "result": result})

    def fail(self, job: Job, error_class: str, message: str) -> None:
        self._send("POST", f"/internal/v1/jobs/{job.id}/fail",
                   json={"generation": job.generation, "class": error_class,
                         "message": message[:200]})

    def release(self, job: Job, reason: str) -> None:
        self._send("POST", f"/internal/v1/jobs/{job.id}/release",
                   json={"generation": job.generation, "reason": reason})
