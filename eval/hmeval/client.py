"""Minimal client for the hearthd public API (schemas/CONTRACT.md section 5)."""

from __future__ import annotations

import json
import urllib.error
import urllib.parse
import urllib.request
from http.cookiejar import CookieJar


class APIError(Exception):
    pass


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None  # credentials and household data go only to the configured address


def check_url(url: str) -> str:
    parts = urllib.parse.urlsplit(url)
    local = parts.hostname in ("127.0.0.1", "localhost", "::1")
    if parts.scheme != "https" and not (parts.scheme == "http" and local):
        raise APIError("the core URL must be https, or http on loopback")
    return url.rstrip("/")


class Client:
    def __init__(self, url: str):
        self.url = check_url(url)
        self.csrf = ""
        self.opener = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), _NoRedirect(),
            urllib.request.HTTPCookieProcessor(CookieJar()))

    def call(self, method: str, path: str, body=None, **query):
        url = f"{self.url}/api/v1{path}"
        if query:
            url += "?" + urllib.parse.urlencode(query)
        headers = {"Content-Type": "application/json"}
        if method != "GET" and self.csrf:
            headers["X-CSRF-Token"] = self.csrf
        data = None if body is None else json.dumps(body).encode()
        request = urllib.request.Request(url, data=data, headers=headers, method=method)
        try:
            with self.opener.open(request, timeout=300) as response:
                raw = response.read()
        except urllib.error.HTTPError as exc:
            raise APIError(f"{method} {path}: HTTP {exc.code}") from None
        except urllib.error.URLError as exc:
            raise APIError(f"{method} {path}: {type(exc.reason).__name__}") from None
        return json.loads(raw) if raw.strip() else None

    def login(self, name: str, password: str) -> None:
        self.csrf = self.call("POST", "/auth/login", {"name": name, "password": password})["csrf"]
