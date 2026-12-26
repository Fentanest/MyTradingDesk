"""Shared fake HTTP responses for tradingagents unit tests."""

from __future__ import annotations

import requests


def build_response(
    url: str,
    status_code: int,
    body: str,
    *,
    headers: dict[str, str] | None = None,
) -> requests.Response:
    response = requests.Response()
    response.status_code = status_code
    response.url = url
    response._content = body.encode("utf-8")
    response.encoding = "utf-8"
    response.headers.update(headers or {})
    return response


def make_fake_request_text(routes, *, recorder=None):
    """Build a ``fake_request_text`` double dispatching URLs to responses.

    ``routes`` is an iterable of ``(matcher, responder)`` pairs.  ``matcher`` is
    either an exact URL string or a predicate over the URL.  ``responder`` is
    either a response object or a callable ``(url, kwargs) -> Response``.
    """

    def fake_request_text(url: str, **kwargs):
        if recorder is not None:
            recorder(url, kwargs)
        for matcher, responder in routes:
            matched = matcher(url) if callable(matcher) else url == matcher
            if matched:
                return responder(url, kwargs) if callable(responder) else responder
        raise AssertionError(f"unexpected URL requested: {url}")

    return fake_request_text


def make_recorded_fake_request_text(records: list[dict[str, object]], routes):
    """Like ``make_fake_request_text`` while recording url/params/headers."""

    def record(url: str, kwargs: dict[str, object]) -> None:
        records.append(
            {
                "url": url,
                "params": kwargs.get("params") or {},
                "headers": kwargs.get("headers") or {},
            }
        )

    return make_fake_request_text(routes, recorder=record)
