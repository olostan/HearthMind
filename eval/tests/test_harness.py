"""Manifest validation, the public-API runner against a fake server, and URL safety."""

import json
import threading
from datetime import datetime, timedelta
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

import pytest

from hmeval import client, manifest, runner, seed

SYNTHETIC = Path(__file__).resolve().parents[1] / "golden" / "synthetic" / "manifest.json"
BASE = datetime.fromisoformat("2026-01-05T08:00:00+02:00")


def test_synthetic_set_is_valid_and_covers_negatives():
    data = manifest.load(SYNTHETIC)
    assert data["synthetic"]
    assert any(not q["answerable"] for q in data["questions"])
    assert {q["language"] for q in data["questions"]} == {"en", "uk"}
    objects = [o for c in data["clips"] for o in c["objects"]]
    assert any(o.get("entity", "") is None for o in objects)  # unknown subjects
    assert any(o.get("similar_to") for o in objects)  # ambiguity
    assert any(o.get("missed") for o in objects)


@pytest.mark.parametrize("change", [
    lambda d: d["clips"][0].update(camera="nope"),
    lambda d: d["clips"][0]["objects"][0].update(entity="nobody"),
    lambda d: d["clips"][0]["objects"][0].update(category="dragon"),
    lambda d: d["clips"][0]["objects"][0].update(category="dog"),
    lambda d: d["episodes"].append([d["clips"][0]["key"]]),
    lambda d: d["questions"][0].update(question="on {date:nope}?"),
    lambda d: d["searches"][0].update(relevant=["nope"]),
])
def test_manifest_typos_are_errors(change):
    data = json.loads(SYNTHETIC.read_text())
    change(data)
    with pytest.raises(manifest.Invalid):
        manifest.validate(data)


def test_relative_times_need_a_base_and_fill_question_dates():
    data = manifest.load(SYNTHETIC)
    with pytest.raises(manifest.Invalid):
        manifest.clip_start(data["clips"][0], None)
    assert "2026-01-05" in manifest.question_text(data["questions"][0], data, BASE)


def test_credentials_only_go_to_loopback_or_https():
    assert client.check_url("https://home.example/") == "https://home.example"
    with pytest.raises(client.APIError):
        client.check_url("http://192.168.1.5:8490")


def test_seeding_refuses_a_real_corpus():
    with pytest.raises(manifest.Invalid):
        seed.seed(None, None, {"synthetic": False}, None, {}, {})


def test_scripted_vectors_have_the_requested_similarity():
    a, b = seed.vector("alex"), seed.vector("stranger", "alex", 0.47)
    assert sum(x * y for x, y in zip(a, b, strict=True)) == pytest.approx(0.47)
    assert sum(x * x for x in b) == pytest.approx(1)


class Fake(BaseHTTPRequestHandler):
    """A tiny hearthd: one camera, two imported clips, one enrolled person."""

    seen: list = []

    def log_message(self, *args):
        pass

    def reply(self, body, cookie=False):
        data = json.dumps(body).encode()
        self.send_response(200)
        if cookie:
            self.send_header("Set-Cookie", "hm_session=s; Path=/; HttpOnly")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        url = urlsplit(self.path)
        path, query = url.path.removeprefix("/api/v1"), parse_qs(url.query)
        if path == "/cameras":
            return self.reply({"items": [{"id": "cam", "slug": "front"}]})
        if path == "/entities":
            return self.reply({"items": [{"id": "E1", "kind": "person", "name": "Alex"}]})
        if path == "/timeline":
            hour = (datetime.fromisoformat(query["from"][0]) + timedelta(seconds=1)).hour
            return self.reply({"items": [{"asset_id": f"A{hour}"}]})
        if path.startswith("/assets/"):
            return self.reply({"analysis": "done", "episode_id": "ep", "tracks": [
                {"category": "person", "start_ms": 0, "end_ms": 900, "identities": [
                    {"entity_id": "E1", "certainty": "likely", "confidence": 0.7}]}]})
        return self.reply({"mode": "lexical", "items": [{"clip": {"asset_id": "A8"}}]})

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        Fake.seen.append((self.path, self.headers.get("X-CSRF-Token"),
                          self.headers.get("Cookie"), body))
        if self.path.endswith("/login"):
            return self.reply({"csrf": "token"}, cookie=True)
        return self.reply({"unsupported": None, "statements": [
            {"origin": "observed", "text": "x", "evidence": [{"asset_id": "A7"}]}]})


def test_runner_scores_through_the_public_api_only():
    server = ThreadingHTTPServer(("127.0.0.1", 0), Fake)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    data = manifest.validate({
        "schema": 1, "name": "t", "cameras": [{"slug": "front"}],
        "entities": [{"key": "alex", "kind": "person", "name": "Alex"}],
        "clips": [
            {"key": "k7", "camera": "front", "start": "2026-01-05T07:00:00+02:00",
             "objects": [{"category": "person", "entity": "alex"}]},
            {"key": "k8", "camera": "front", "start": "2026-01-05T08:00:00+02:00",
             "objects": [{"category": "person", "entity": None}]}],
        "episodes": [["k7"], ["k8"]],
        "questions": [{"id": "q", "language": "en", "question": "who on {date:k7}?",
                       "answerable": True, "expect_clips": ["k7"]}],
        "searches": [{"language": "uk", "query": "людина", "relevant": ["k8"]}]})
    api = client.Client(f"http://127.0.0.1:{server.server_port}")
    api.login("u", "p")
    report = runner.run(api, data)
    server.shutdown()
    assert report["identity"]["classes"]["person"]["false_accept"]["count"] == 1
    assert report["identity"]["classes"]["person"]["false_reject"]["value"] == 0.0
    assert report["episodes"]["false_merge"]["value"] == 1.0
    assert report["ask"]["en"]["unsupported_assertion"]["value"] == 0.0
    assert report["search"]["uk"]["recall@1"] == 1.0
    assert all(path.startswith("/api/v1/") for path, *_ in Fake.seen)
    ask = next(s for s in Fake.seen if s[0].endswith("/ask"))
    assert ask[1] == "token" and "hm_session=s" in ask[2] and "2026-01-05" in ask[3]["question"]
