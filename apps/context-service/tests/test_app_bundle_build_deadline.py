from __future__ import annotations

from dataclasses import replace
from threading import Event
import time

import pytest

from service import app


def _deadline_settings(base):
    return replace(
        base,
        bundle_build_max_attempts=3,
        bundle_build_retry_backoff_seconds=0.01,
        bundle_build_deadline_seconds=0.03,
    )


def _slow_builder(release: Event, calls: list[int]):
    def build(*_args, **_kwargs):
        calls.append(1)
        release.wait(timeout=0.2)
        return {"status": "ok", "warnings": [], "source_timings_ms": {}}

    return build


def test_bundle_deadline_stops_retrying_and_returns_before_worker(monkeypatch):
    release = Event()
    calls: list[int] = []
    settings = _deadline_settings(app.get_settings())
    monkeypatch.setattr(app, "get_settings", lambda: settings)
    monkeypatch.setattr(app, "_build_bundle", _slow_builder(release, calls))
    monkeypatch.setattr(app, "load_cached_bundle", lambda *_args, **_kwargs: None)
    monkeypatch.setattr(app, "load_latest_bundle", lambda *_args, **_kwargs: None)

    started = time.monotonic()
    try:
        with pytest.raises(app.BundleBuildDeadlineExceeded):
            app._load_or_build_bundle(
                "kr",
                "005930",
                "2026-05-23",
                force_refresh=True,
                register=False,
            )
    finally:
        release.set()

    assert time.monotonic() - started < 0.12
    assert len(calls) == 1


def test_bundle_deadline_marks_stale_fallback_instead_of_silent_ok(monkeypatch):
    release = Event()
    calls: list[int] = []
    stale = {
        "market": "kr",
        "ticker": "005930",
        "analysis_date": "2026-05-23",
        "status": "ok",
        "warnings": [],
        "source_timings_ms": {},
        "panels": {},
    }
    settings = _deadline_settings(app.get_settings())
    monkeypatch.setattr(app, "get_settings", lambda: settings)
    monkeypatch.setattr(app, "_build_bundle", _slow_builder(release, calls))
    monkeypatch.setattr(app, "load_cached_bundle", lambda *_args, **_kwargs: dict(stale))
    monkeypatch.setattr(app, "load_latest_bundle", lambda *_args, **_kwargs: None)
    monkeypatch.setattr(app, "_record_bundle_build_history", lambda **_kwargs: None)

    try:
        result = app._load_or_build_bundle(
            "kr",
            "005930",
            "2026-05-23",
            force_refresh=True,
            register=False,
        )
    finally:
        release.set()

    assert len(calls) == 1
    assert result["status"] == "stale"
    assert "deadline" in result["stale_reason"]
    assert any("serving cached copy" in warning for warning in result["warnings"])
