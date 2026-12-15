from __future__ import annotations

import fcntl
import hashlib
import json
import os
import threading
import time
from datetime import UTC, datetime, timedelta
from pathlib import Path
from types import SimpleNamespace

import pytest
import requests

from service.providers.adapters import us_sec
from service.source_maintenance import SourceMaintenanceManager


class _Response:
    def __init__(self, payload=None, *, status_code=200, text="", headers=None, http_version=11):
        self._payload = payload if payload is not None else {}
        self.status_code = status_code
        self.text = text
        self.headers = headers or {}
        self.raw = SimpleNamespace(version=http_version)

    def json(self):
        return self._payload

    def raise_for_status(self):
        if self.status_code >= 400:
            raise requests.HTTPError(f"HTTP {self.status_code}")


@pytest.fixture(autouse=True)
def _reset_sec_request_state(monkeypatch, tmp_path):
    monkeypatch.setenv("SEC_API_USER_AGENT", "mytradingdesk test-contact@example.com")
    monkeypatch.delenv("SEC_REQUEST_MIN_INTERVAL_SECONDS", raising=False)
    monkeypatch.setattr(
        us_sec,
        "get_settings",
        lambda: SimpleNamespace(data_root=str(tmp_path)),
    )


def test_sec_request_refuses_missing_user_agent_before_network(monkeypatch):
    monkeypatch.delenv("SEC_API_USER_AGENT", raising=False)
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(AssertionError("anonymous SEC request attempted")),
    )

    with pytest.raises(us_sec.SecConfigurationError):
        us_sec._request_json("https://data.sec.gov/example.json")


def test_sec_request_refuses_browser_impersonation_before_network(monkeypatch):
    monkeypatch.setenv(
        "SEC_API_USER_AGENT",
        "Mozilla/5.0 contact@example.com",
    )
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("browser-impersonating SEC request attempted")
        ),
    )

    with pytest.raises(us_sec.SecConfigurationError, match="browser impersonation"):
        us_sec._request_json("https://data.sec.gov/example.json")


def test_sec_request_requires_contact_email_before_network(monkeypatch):
    monkeypatch.setenv("SEC_API_USER_AGENT", "MyTradingDesk/1.0")
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("uncontactable SEC request attempted")
        ),
    )

    with pytest.raises(us_sec.SecConfigurationError, match="contact email"):
        us_sec._request_json("https://data.sec.gov/example.json")


def test_sec_transport_matches_declared_edgar_header_shape(monkeypatch):
    captured = {}
    response = _Response({"ok": True})

    def fake_get(url, **kwargs):
        captured["url"] = url
        captured.update(kwargs)
        return response

    monkeypatch.setattr(us_sec.requests, "get", fake_get)

    actual = us_sec._sec_http_get(
        "https://data.sec.gov/example.json",
        headers=us_sec._sec_headers(),
        timeout=25.0,
    )

    assert actual is response
    assert set(captured) == {"url", "headers", "timeout", "allow_redirects"}
    assert captured["allow_redirects"] is False
    assert captured["headers"]["User-Agent"] == "mytradingdesk test-contact@example.com"
    assert captured["headers"]["Accept-Encoding"] == "gzip, deflate"
    assert captured["headers"]["Host"] == "data.sec.gov"
    assert "Accept" not in captured["headers"]
    assert "Mozilla/" not in captured["headers"]["User-Agent"]


def test_sec_transport_rejects_non_sec_host_before_network(monkeypatch):
    monkeypatch.setattr(
        us_sec.requests,
        "get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("non-SEC request attempted")
        ),
    )

    with pytest.raises(us_sec.SecConfigurationError, match="unsupported SEC host"):
        us_sec._sec_http_get(
            "https://example.com/company_tickers.json",
            headers=us_sec._sec_headers(),
            timeout=25.0,
        )


def test_sec_diagnostics_records_curl_http2_version():
    response = _Response({"ok": True})
    response.http_version = 3

    evidence = us_sec._sec_response_diagnostics(
        response,
        request_headers={"User-Agent": "mytradingdesk test-contact@example.com"},
        started_at=datetime.now(UTC),
    )

    assert evidence["http_version"] == "HTTP/2"


def test_sec_requests_are_process_serialized(monkeypatch):
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    active = 0
    maximum_active = 0
    guard = threading.Lock()

    def fake_get(*args, **kwargs):
        nonlocal active, maximum_active
        with guard:
            active += 1
            maximum_active = max(maximum_active, active)
        time.sleep(0.02)
        with guard:
            active -= 1
        return _Response({"ok": True})

    monkeypatch.setattr(us_sec, "_sec_http_get", fake_get)
    threads = [threading.Thread(target=us_sec._request_json, args=(f"https://data.sec.gov/{idx}",)) for idx in range(4)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()

    assert maximum_active == 1


def test_sec_requests_enforce_conservative_minimum_interval(monkeypatch):
    class _Clock:
        def __init__(self):
            self.now = datetime(2026, 8, 28, 0, 0, tzinfo=UTC)
            self.sleeps: list[float] = []

        def utc_now(self):
            return self.now

        def sleep(self, seconds):
            self.sleeps.append(seconds)
            self.now += timedelta(seconds=seconds)

    clock = _Clock()
    monkeypatch.setattr(us_sec, "_utc_now", clock.utc_now)
    monkeypatch.setattr(us_sec.time, "sleep", clock.sleep)
    monkeypatch.setattr(us_sec, "_sec_http_get", lambda *args, **kwargs: _Response({"ok": True}))

    us_sec._request_json("https://data.sec.gov/one")
    us_sec._request_json("https://data.sec.gov/two")

    assert clock.sleeps == [pytest.approx(us_sec._SEC_REQUEST_MIN_INTERVAL_SECONDS)]


def test_sec_rate_slot_is_durable_and_host_auditable(monkeypatch, tmp_path):
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: _Response({"ok": True}),
    )

    assert us_sec._request_json("https://data.sec.gov/one") == {"ok": True}

    diagnostics = tmp_path / "diagnostics"
    rate_state = diagnostics / "sec-egress-rate-state.json"
    rate_lock = diagnostics / ".sec-egress-rate.lock"
    payload = json.loads(rate_state.read_text(encoding="utf-8"))
    assert payload["schema_version"] == 1
    assert payload["last_result"] == "http_ok"
    assert payload["inflight_until_utc"] is None
    assert rate_state.stat().st_mode & 0o777 == 0o640
    assert rate_lock.stat().st_mode & 0o777 == 0o660
    evidence = us_sec.sec_recovery_file_evidence(tmp_path)
    assert evidence["rate_state_sha256"] == hashlib.sha256(
        rate_state.read_bytes()
    ).hexdigest()
    assert evidence["rate_state_mode"] == "0o640"
    assert evidence["rate_lock_mode"] == "0o660"


def test_sec_persistent_rate_lock_opens_existing_read_only_lock(
    monkeypatch, tmp_path: Path
):
    diagnostics = tmp_path / "diagnostics"
    diagnostics.mkdir()
    lock_path = diagnostics / ".sec-egress-rate.lock"
    lock_path.write_bytes(b"")
    lock_path.chmod(0o440)
    monkeypatch.setattr(os, "geteuid", lambda: os.getuid() + 1)
    chmod_calls: list[Path] = []
    chown_calls: list[Path] = []
    real_chmod = os.chmod
    real_chown = os.chown

    def recording_chmod(path, mode, *args, **kwargs):
        chmod_calls.append(Path(path))
        return real_chmod(path, mode, *args, **kwargs)

    def recording_chown(path, uid, gid, *args, **kwargs):
        chown_calls.append(Path(path))
        return real_chown(path, uid, gid, *args, **kwargs)

    monkeypatch.setattr(os, "chmod", recording_chmod)
    monkeypatch.setattr(os, "chown", recording_chown)
    real_open = os.open
    lock_open_flags: list[int] = []

    def recording_open(path, flags, *args, **kwargs):
        if Path(path) == lock_path:
            lock_open_flags.append(flags)
        return real_open(path, flags, *args, **kwargs)

    monkeypatch.setattr(os, "open", recording_open)
    nofollow = getattr(os, "O_NOFOLLOW", 0)

    with us_sec._sec_persistent_rate_lock() as state_path:
        assert state_path == diagnostics / "sec-egress-rate-state.json"
        assert lock_open_flags
        opened_flags = lock_open_flags[-1]
        assert (opened_flags & os.O_ACCMODE) == os.O_RDONLY
        assert not (opened_flags & (os.O_WRONLY | os.O_RDWR))
        assert not (opened_flags & os.O_CREAT)
        assert (opened_flags & nofollow) == nofollow
        second = real_open(lock_path, os.O_RDONLY | nofollow)
        try:
            with pytest.raises(BlockingIOError):
                fcntl.flock(second, fcntl.LOCK_EX | fcntl.LOCK_NB)
        finally:
            os.close(second)

    assert chmod_calls == []
    assert chown_calls == []
    assert lock_path.stat().st_mode & 0o777 == 0o440


def test_sec_persistent_rate_lock_creates_new_lock_with_0660(
    monkeypatch, tmp_path: Path
):
    diagnostics = tmp_path / "diagnostics"
    lock_path = diagnostics / ".sec-egress-rate.lock"
    real_open = os.open
    lock_open_flags: list[int] = []

    def recording_open(path, flags, *args, **kwargs):
        if Path(path) == lock_path:
            lock_open_flags.append(flags)
        return real_open(path, flags, *args, **kwargs)

    monkeypatch.setattr(os, "open", recording_open)
    nofollow = getattr(os, "O_NOFOLLOW", 0)

    with us_sec._sec_persistent_rate_lock() as state_path:
        assert state_path == diagnostics / "sec-egress-rate-state.json"
        assert lock_open_flags
        create_flags = lock_open_flags[-1]
        assert create_flags & os.O_CREAT
        assert create_flags & os.O_EXCL
        assert (create_flags & os.O_ACCMODE) == os.O_RDWR
        assert (create_flags & nofollow) == nofollow
        assert lock_path.stat().st_mode & 0o777 == 0o660

    assert lock_path.stat().st_mode & 0o777 == 0o660


def test_sec_persistent_rate_lock_defaults_shared_group_only_for_root_without_env(
    monkeypatch, tmp_path: Path
):
    diagnostics = tmp_path / "diagnostics"
    lock_path = diagnostics / ".sec-egress-rate.lock"
    monkeypatch.delenv("SEC_RECOVERY_FILE_GID", raising=False)
    monkeypatch.setattr(os, "geteuid", lambda: 0)
    chown_calls: list[tuple[Path, int, int]] = []
    simulated_gid = 0

    def recording_chown(path, uid, gid, *args, **kwargs):
        nonlocal simulated_gid
        chown_calls.append((Path(path), uid, gid))
        if Path(path) == lock_path:
            simulated_gid = gid

    monkeypatch.setattr(os, "chown", recording_chown)
    real_stat = Path.stat

    def stat_as_root_group(path, *args, **kwargs):
        result = real_stat(path, *args, **kwargs)
        if path == lock_path:
            return SimpleNamespace(
                st_uid=result.st_uid, st_gid=simulated_gid, st_mode=result.st_mode
            )
        return result

    monkeypatch.setattr(Path, "stat", stat_as_root_group)
    with us_sec._sec_persistent_rate_lock():
        pass
    monkeypatch.setattr(Path, "stat", real_stat)

    assert chown_calls == [(lock_path, -1, 1000)]
    assert simulated_gid == 1000
    lock_stat = lock_path.stat()
    assert lock_stat.st_mode & 0o777 == 0o660

    descriptor = os.open(lock_path, os.O_RDONLY)
    try:
        fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        fcntl.flock(descriptor, fcntl.LOCK_UN)
    finally:
        os.close(descriptor)


def test_sec_persistent_rate_lock_skips_group_change_for_non_root_without_env(
    monkeypatch, tmp_path: Path
):
    diagnostics = tmp_path / "diagnostics"
    lock_path = diagnostics / ".sec-egress-rate.lock"
    monkeypatch.delenv("SEC_RECOVERY_FILE_GID", raising=False)
    monkeypatch.setattr(os, "geteuid", lambda: 1234)
    chown_calls: list[tuple[object, ...]] = []
    monkeypatch.setattr(
        os, "chown", lambda *args, **kwargs: chown_calls.append(args)
    )
    real_stat = Path.stat

    def stat_as_non_root_owner(path, *args, **kwargs):
        result = real_stat(path, *args, **kwargs)
        if path == lock_path:
            return SimpleNamespace(st_uid=1234, st_gid=1234, st_mode=result.st_mode)
        return result

    monkeypatch.setattr(Path, "stat", stat_as_non_root_owner)
    with us_sec._sec_persistent_rate_lock():
        pass
    monkeypatch.setattr(Path, "stat", real_stat)

    assert chown_calls == []
    assert lock_path.stat().st_mode & 0o777 == 0o660


def test_secure_sec_artifact_skips_chmod_for_foreign_owner(
    monkeypatch, tmp_path: Path
):
    target = tmp_path / "sec-outbound-state.json"
    target.write_text("{}", encoding="utf-8")
    target.chmod(0o644)
    monkeypatch.setenv("SEC_RECOVERY_FILE_GID", str(os.getgid() + 1))
    monkeypatch.setattr(os, "geteuid", lambda: os.getuid() + 1)
    calls: list[str] = []
    monkeypatch.setattr(os, "chmod", lambda *args, **kwargs: calls.append("chmod"))
    monkeypatch.setattr(os, "chown", lambda *args, **kwargs: calls.append("chown"))

    us_sec._secure_sec_artifact(target)

    assert calls == []
    assert target.stat().st_mode & 0o777 == 0o644



def test_sec_rate_state_survives_a_new_request_context(monkeypatch):
    class _Clock:
        def __init__(self):
            self.now = datetime(2026, 8, 28, 0, 0, tzinfo=UTC)
            self.sleeps: list[float] = []

        def utc_now(self):
            return self.now

        def sleep(self, seconds):
            self.sleeps.append(seconds)
            self.now += timedelta(seconds=seconds)

    clock = _Clock()
    monkeypatch.setattr(us_sec, "_utc_now", clock.utc_now)
    monkeypatch.setattr(us_sec.time, "sleep", clock.sleep)
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: _Response({"ok": True}),
    )

    us_sec._request_json("https://data.sec.gov/before-restart")
    # There is no process-local timestamp to reset. A later request derives
    # its wait exclusively from the durable state file.
    us_sec._request_json("https://data.sec.gov/after-restart")

    assert clock.sleeps == [pytest.approx(us_sec._SEC_REQUEST_MIN_INTERVAL_SECONDS)]


def test_sec_corrupt_persistent_rate_state_fails_closed_before_network(
    monkeypatch, tmp_path
):
    diagnostics = tmp_path / "diagnostics"
    diagnostics.mkdir()
    (diagnostics / "sec-egress-rate-state.json").write_text(
        "not-json", encoding="utf-8"
    )
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response({"ok": True})

    monkeypatch.setattr(us_sec, "_sec_http_get", fake_get)

    with pytest.raises(us_sec.SecRateLimitError, match="unreadable"):
        us_sec._request_json("https://data.sec.gov/blocked")

    assert calls == 0


@pytest.mark.parametrize(
    "payload",
    [
        {"schema_version": True},
        {"schema_version": 1, "next_allowed_at_utc": "not-a-timestamp"},
        {"schema_version": 1, "backoff_until_utc": "2026-08-28"},
    ],
)
def test_sec_invalid_persistent_rate_fields_fail_closed_before_network(
    monkeypatch, tmp_path, payload
):
    diagnostics = tmp_path / "diagnostics"
    diagnostics.mkdir()
    (diagnostics / "sec-egress-rate-state.json").write_text(
        json.dumps(payload), encoding="utf-8"
    )
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("invalid SEC rate state reached transport")
        ),
    )

    with pytest.raises(us_sec.SecRateLimitError):
        us_sec._request_json("https://data.sec.gov/blocked")


def test_sec_production_interval_below_one_second_is_rejected_before_network(
    monkeypatch,
):
    monkeypatch.setenv("SEC_REQUEST_MIN_INTERVAL_SECONDS", "0.25")
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response({"ok": True})

    monkeypatch.setattr(us_sec, "_sec_http_get", fake_get)

    with pytest.raises(us_sec.SecConfigurationError, match="at least 1.0"):
        us_sec._request_json("https://data.sec.gov/blocked")

    assert calls == 0


@pytest.mark.parametrize("configured", ["nan", "inf", "-inf"])
def test_sec_non_finite_production_interval_is_rejected_before_network(
    monkeypatch, configured
):
    monkeypatch.setenv("SEC_REQUEST_MIN_INTERVAL_SECONDS", configured)
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("invalid SEC interval reached transport")
        ),
    )

    with pytest.raises(us_sec.SecConfigurationError, match="at least 1.0"):
        us_sec._request_json("https://data.sec.gov/blocked")


def test_sec_server_error_opens_persistent_exponential_backoff(monkeypatch):
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response(status_code=503, text="temporarily unavailable")

    monkeypatch.setattr(us_sec, "_sec_http_get", fake_get)

    with pytest.raises(requests.HTTPError):
        us_sec._request_json("https://data.sec.gov/first")
    with pytest.raises(us_sec.SecRateLimitError) as blocked:
        us_sec._request_json("https://data.sec.gov/second")

    assert calls == 1
    assert blocked.value.retry_after_seconds > 0
    state_path, _ = us_sec._sec_rate_paths()
    state = json.loads(state_path.read_text(encoding="utf-8"))
    assert state["last_failure_class"] == "server"
    assert state["failure_streak"] == 1


def test_sec_transport_error_opens_persistent_exponential_backoff(monkeypatch):
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        raise requests.ConnectionError("mock disconnect")

    monkeypatch.setattr(us_sec, "_sec_http_get", fake_get)

    with pytest.raises(requests.ConnectionError):
        us_sec._request_json("https://data.sec.gov/first")
    with pytest.raises(us_sec.SecRateLimitError) as blocked:
        us_sec._request_json("https://data.sec.gov/second")

    assert calls == 1
    assert blocked.value.retry_after_seconds > 0
    state_path, _ = us_sec._sec_rate_paths()
    state = json.loads(state_path.read_text(encoding="utf-8"))
    assert state["last_failure_class"] == "transport"
    assert state["failure_streak"] == 1


def test_sec_rate_threshold_opens_persistent_backoff_without_retry(monkeypatch):
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response(
            status_code=403,
            text="SEC.gov | Request Rate Threshold Exceeded",
            headers={
                "Date": "Fri, 28 Aug 2026 02:29:04 GMT",
                "Retry-After": "600",
                "Set-Cookie": "must-not-be-persisted=secret",
                "X-Akamai-Request-ID": "edge-reference-123",
            },
        )

    monkeypatch.setattr(us_sec, "_sec_http_get", fake_get)

    with pytest.raises(us_sec.SecRateLimitError) as first:
        us_sec._request_json("https://data.sec.gov/first")
    with pytest.raises(us_sec.SecRateLimitError) as second:
        us_sec._request_json("https://data.sec.gov/second")

    assert first.value.retry_after_seconds == us_sec._SEC_RATE_BACKOFF_SECONDS
    assert second.value.retry_after_seconds > 0
    assert calls == 1
    diagnostics_root = Path(us_sec.get_settings().data_root) / "diagnostics"
    state = json.loads(
        (diagnostics_root / "sec-outbound-state.json").read_text(encoding="utf-8")
    )
    evidence = state["response_diagnostics"]
    assert evidence["classification"] == "rate_threshold"
    assert evidence["http_version"] == "HTTP/1.1"
    assert evidence["body_excerpt"] == "SEC.gov | Request Rate Threshold Exceeded"
    assert evidence["body_sha256"] == hashlib.sha256(
        b"SEC.gov | Request Rate Threshold Exceeded"
    ).hexdigest()
    assert evidence["response_headers"]["retry-after"] == "600"
    assert evidence["response_headers"]["x-akamai-request-id"] == "edge-reference-123"
    assert "set-cookie" not in evidence["response_headers"]


def test_sec_diagnostics_preserves_small_error_page_and_prefers_specific_reason():
    body = (
        "SEC.gov | Request Rate Threshold Exceeded "
        + ("x" * 1_800)
        + " undeclared automated tool reference-id=edge-123"
    )
    response = _Response(status_code=403, text=body)

    evidence = us_sec._sec_response_diagnostics(
        response,
        request_headers={"User-Agent": "mytradingdesk test-contact@example.com"},
        started_at=datetime.now(UTC),
    )

    assert evidence["classification"] == "undeclared_automated_tool"
    assert evidence["body_bytes"] == len(body.encode())
    assert evidence["body_excerpt"] == body
    assert evidence["body_excerpt"].endswith("reference-id=edge-123")


def test_exact_anchor_recovery_override_bypasses_prior_backoff_once(
    monkeypatch, tmp_path
):
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    now = datetime.now(UTC)
    state_path, _ = us_sec._sec_rate_paths()
    state_path.parent.mkdir(parents=True, exist_ok=True)
    state_path.write_text(
        json.dumps(
            {
                "schema_version": 1,
                "failure_streak": 1,
                "last_failure_class": "throttle",
                "backoff_until_utc": (now + timedelta(hours=24)).isoformat(),
            }
        ),
        encoding="utf-8",
    )

    reserved = us_sec._reserve_sec_rate_slot(
        state_path,
        recovery_cooldown_override=True,
    )

    assert reserved >= now
    payload = json.loads(state_path.read_text(encoding="utf-8"))
    assert payload["last_reserved_at_utc"] == reserved.isoformat()


def test_queued_consumer_is_stopped_after_first_rate_threshold(monkeypatch):
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    entered = threading.Event()
    release = threading.Event()
    calls = 0
    failures: list[BaseException] = []

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        entered.set()
        assert release.wait(timeout=2)
        return _Response(
            status_code=403,
            text="SEC.gov | Request Rate Threshold Exceeded",
        )

    def request(url: str) -> None:
        try:
            us_sec._request_json(url)
        except Exception as exc:  # capture thread result for exact assertions
            failures.append(exc)

    monkeypatch.setattr(us_sec, "_sec_http_get", fake_get)
    first = threading.Thread(target=request, args=("https://data.sec.gov/first",))
    second = threading.Thread(target=request, args=("https://data.sec.gov/second",))
    first.start()
    assert entered.wait(timeout=2)
    second.start()
    release.set()
    first.join(timeout=2)
    second.join(timeout=2)

    assert not first.is_alive()
    assert not second.is_alive()
    assert calls == 1
    assert len(failures) == 2
    assert {type(exc) for exc in failures} == {
        us_sec.SecRateLimitError,
        us_sec.SecRecoveryBlocked,
    }


def _write_recovery_state(
    root: Path,
    *,
    started_at: datetime,
    explicit_fields: bool = True,
) -> None:
    diagnostics = root / "diagnostics"
    diagnostics.mkdir(exist_ok=True)
    payload = {
        "record_type": "sec_outbound_anchor",
        "eligible_for_cooldown": True,
        "last_sent_at_utc": started_at.astimezone(UTC).isoformat(),
        "origin": "route:bundle:bundle:consumer=tradingagents",
        "host": "www.sec.gov",
        "endpoint_class": "ticker_map",
    }
    if explicit_fields:
        payload.update(
            {
                "status_code": 403,
                "result": "http_error",
                "recovery_probe_required": True,
                "active_probe_origin": None,
            }
        )
    (diagnostics / "sec-outbound-state.json").write_text(
        json.dumps(payload), encoding="utf-8"
    )


def test_legacy_real_anchor_blocks_normal_consumer_until_probe(monkeypatch, tmp_path):
    _write_recovery_state(
        tmp_path,
        started_at=datetime.now(UTC) - timedelta(days=2),
        explicit_fields=False,
    )
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("normal consumer must not consume the recovery probe")
        ),
    )

    with pytest.raises(us_sec.SecRecoveryBlocked) as blocked:
        us_sec._request_json("https://www.sec.gov/files/company_tickers.json")

    assert blocked.value.retry_after_seconds == 0
    events = [
        json.loads(line)
        for line in (tmp_path / "diagnostics" / "sec-outbound-audit.jsonl")
        .read_text(encoding="utf-8")
        .splitlines()
    ]
    assert events[-1]["outcome"] == "skipped"
    assert events[-1]["result"] == "recovery_probe_required"


def test_one_hundred_normal_consumers_cannot_steal_eligible_probe(monkeypatch, tmp_path):
    _write_recovery_state(
        tmp_path,
        started_at=datetime.now(UTC) - timedelta(days=2),
        explicit_fields=True,
    )
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("normal consumers must remain cache-only")
        ),
    )
    for _ in range(100):
        with pytest.raises(us_sec.SecRecoveryBlocked):
            us_sec._request_json("https://www.sec.gov/files/company_tickers.json")
    events = [
        json.loads(line)
        for line in (tmp_path / "diagnostics" / "sec-outbound-audit.jsonl")
        .read_text(encoding="utf-8")
        .splitlines()
    ]
    assert len(events) == 100
    assert {event["outcome"] for event in events} == {"skipped"}


def test_tagged_probe_is_blocked_before_persisted_24_hour_gate(monkeypatch, tmp_path):
    _write_recovery_state(tmp_path, started_at=datetime.now(UTC))
    manager = SourceMaintenanceManager()
    token = str(manager.begin("sec", "test", 0)["lease_token"])
    monkeypatch.setattr(us_sec, "source_maintenance", manager)
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("early probe must be stopped before transport")
        ),
    )

    try:
        with manager.build("financials_probe", token):
            with pytest.raises(us_sec.SecRecoveryBlocked) as blocked:
                us_sec._request_json("https://www.sec.gov/files/company_tickers.json")
        assert blocked.value.retry_after_seconds > 23 * 60 * 60
    finally:
        manager.end(token)


def test_anchor_bound_diagnostic_override_allows_exactly_tagged_transport(
    monkeypatch, tmp_path
):
    started_at = datetime.now(UTC)
    _write_recovery_state(tmp_path, started_at=started_at)
    manager = SourceMaintenanceManager()
    token = str(manager.begin("sec", "diagnostic", 0)["lease_token"])
    calls: list[str] = []
    monkeypatch.setenv("SEC_RECOVERY_DIAGNOSTIC_ANCHOR", started_at.isoformat())
    monkeypatch.setattr(us_sec, "source_maintenance", manager)
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda url, **kwargs: (calls.append(url), _Response({"ok": True}))[1],
    )

    try:
        with manager.build("financials_diagnostic", token):
            assert us_sec._request_json(
                "https://www.sec.gov/files/company_tickers.json",
                recovery_cooldown_override=True,
            ) == {"ok": True}
        assert calls == ["https://www.sec.gov/files/company_tickers.json"]
        state = json.loads(
            (tmp_path / "diagnostics" / "sec-outbound-state.json").read_text(
                encoding="utf-8"
            )
        )
        assert state["result"] == "http_ok"
        assert state["response_diagnostics"]["classification"] == "success"
    finally:
        manager.end(token)


def test_diagnostic_override_never_admits_untagged_consumer(monkeypatch, tmp_path):
    started_at = datetime.now(UTC)
    _write_recovery_state(tmp_path, started_at=started_at)
    monkeypatch.setenv("SEC_RECOVERY_DIAGNOSTIC_ANCHOR", started_at.isoformat())
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("untagged diagnostic override reached transport")
        ),
    )

    with pytest.raises(us_sec.SecRecoveryBlocked):
        us_sec._request_json(
            "https://www.sec.gov/files/company_tickers.json",
            recovery_cooldown_override=True,
        )


def test_one_eligible_probe_build_can_finish_all_legs_then_open_gate(
    monkeypatch, tmp_path
):
    _write_recovery_state(
        tmp_path,
        started_at=datetime.now(UTC) - timedelta(days=2),
    )
    manager = SourceMaintenanceManager()
    token = str(manager.begin("sec", "test", 0)["lease_token"])
    calls: list[str] = []
    monkeypatch.setattr(us_sec, "source_maintenance", manager)
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda url, **kwargs: (calls.append(url), _Response({"ok": True}))[1],
    )

    try:
        with manager.build("financials_probe", token):
            us_sec._request_json("https://www.sec.gov/files/company_tickers.json")
            us_sec._request_json("https://data.sec.gov/submissions/CIK1.json")
            us_sec._request_json(
                "https://data.sec.gov/api/xbrl/companyfacts/CIK1.json"
            )
        assert manager.probe_completion_allowed("sec", token) is True
        assert us_sec.mark_sec_recovery_probe_succeeded(tmp_path) is True
        manager.end(token)
        token = ""

        us_sec._request_json("https://data.sec.gov/normal-after-recovery.json")
        assert len(calls) == 4
        decision = us_sec.sec_cooldown_anchor(tmp_path)
        assert decision["recovery_probe_required"] is False
    finally:
        if token:
            manager.end(token)


def _operating_sec_diagnostics(context_root: Path | None = None) -> Path:
    explicit = os.getenv("CONTEXT_SERVICE_OPERATING_DATA_ROOT", "").strip()
    if explicit:
        return Path(explicit) / "diagnostics"
    context_root = context_root or Path(__file__).resolve().parents[1]
    if context_root in {Path("/app"), Path("/src")}:
        # Track D Compose uses an exact diagnostics overlay at this path.
        return Path("/app/data/diagnostics")
    # Host checkout: <repo>/apps/context-service/tests -> <repo>/data/context-service
    return context_root.parents[1] / "data" / "context-service" / "diagnostics"


def test_operating_diagnostics_default_paths_without_env(monkeypatch):
    monkeypatch.delenv("CONTEXT_SERVICE_OPERATING_DATA_ROOT", raising=False)
    host_context_root = Path(__file__).resolve().parents[1]
    if host_context_root == Path("/src"):
        expected_host_path = Path("/app/data/diagnostics")
    else:
        expected_host_path = (
            host_context_root.parents[1]
            / "data"
            / "context-service"
            / "diagnostics"
        )
    assert _operating_sec_diagnostics(host_context_root) == expected_host_path
    assert _operating_sec_diagnostics(Path("/app")) == Path(
        "/app/data/diagnostics"
    )
    assert _operating_sec_diagnostics(Path("/src")) == Path(
        "/app/data/diagnostics"
    )


def _operating_sec_composite_hash() -> str:
    diagnostics = _operating_sec_diagnostics()
    digest = hashlib.sha256()
    for name in (
        "sec-outbound-audit.jsonl",
        "sec-outbound-state.json",
        "sec-egress-rate-state.json",
    ):
        path = diagnostics / name
        digest.update(name.encode())
        digest.update(path.read_bytes() if path.exists() else b"<missing>")
    return digest.hexdigest()


def test_mock_sec_transport_cannot_change_operating_audit_or_state(monkeypatch):
    before = _operating_sec_composite_hash()
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: _Response({"ok": True}),
    )

    assert us_sec._request_json("https://data.sec.gov/mock-only.json") == {"ok": True}
    assert _operating_sec_composite_hash() == before


def test_operating_hash_root_can_be_bound_to_the_real_mount(monkeypatch, tmp_path):
    root = tmp_path / "context-service"
    diagnostics = root / "diagnostics"
    diagnostics.mkdir(parents=True)
    state = diagnostics / "sec-outbound-state.json"
    state.write_text('{"record_type":"sec_outbound_anchor"}', encoding="utf-8")
    monkeypatch.setenv("CONTEXT_SERVICE_OPERATING_DATA_ROOT", str(root))

    before = _operating_sec_composite_hash()
    assert _operating_sec_diagnostics() == diagnostics
    state.write_text('{"record_type":"changed"}', encoding="utf-8")
    assert _operating_sec_composite_hash() != before


def test_invalidated_mock_state_is_never_a_cooldown_anchor(tmp_path: Path):
    diagnostics = tmp_path / "diagnostics"
    diagnostics.mkdir()
    (diagnostics / "sec-outbound-state.json").write_text(
        json.dumps(
            {
                "record_type": "invalidated_test_anchor",
                "last_sent_at_utc": "2026-08-26T09:15:56+00:00",
                "eligible_for_cooldown": False,
            }
        ),
        encoding="utf-8",
    )

    decision = us_sec.sec_cooldown_anchor(tmp_path)

    assert decision["eligible"] is False
    assert decision["reason"] == "test_anchor_invalidated"


def test_real_sent_state_is_the_only_cooldown_anchor(tmp_path: Path):
    diagnostics = tmp_path / "diagnostics"
    diagnostics.mkdir()
    (diagnostics / "sec-outbound-state.json").write_text(
        json.dumps(
            {
                "record_type": "sec_outbound_anchor",
                "eligible_for_cooldown": True,
                "last_sent_at_utc": "2026-08-26T09:32:51+00:00",
            }
        ),
        encoding="utf-8",
    )

    decision = us_sec.sec_cooldown_anchor(tmp_path)

    assert decision["eligible"] is True
    assert decision["reason"] == "actual_sent"
    assert decision["next_eligible_at_utc"] == "2026-08-27T09:32:51+00:00"


def test_sec_audit_rotation_preserves_latest_actual_anchor(monkeypatch, tmp_path: Path):
    monkeypatch.setattr(us_sec, "_SEC_AUDIT_MAX_BYTES", 1)
    first = datetime(2026, 8, 26, 1, 0, tzinfo=UTC)
    second = datetime(2026, 8, 27, 1, 11, 11, 689708, tzinfo=UTC)
    us_sec._record_sec_outbound(
        "https://www.sec.gov/files/company_tickers.json",
        outcome="sent",
        origin="route:bundle:first",
        result="http_error",
        started_at=first,
        status_code=403,
    )
    us_sec._record_sec_outbound(
        "https://www.sec.gov/files/company_tickers.json",
        outcome="sent",
        origin="route:bundle:latest",
        result="http_error",
        started_at=second,
        status_code=403,
    )

    diagnostics = tmp_path / "diagnostics"
    assert (diagnostics / "sec-outbound-audit.jsonl.1").is_file()
    verdict = us_sec.sec_recovery_preflight(second.isoformat(), tmp_path)
    assert verdict["ok"] is True
    assert verdict["last_sent_at_utc"] == second.isoformat()
    outbound_files = list(diagnostics.glob("sec-outbound-*"))
    assert outbound_files, "SEC outbound rotation must leave actual diagnostic files"
    for path in outbound_files:
        assert path.stat().st_mode & 0o777 == 0o640


def test_startup_hardens_existing_sec_recovery_files_without_rewriting(tmp_path: Path):
    diagnostics = tmp_path / "diagnostics"
    diagnostics.mkdir()
    artifacts = {
        "sec-outbound-state.json": b'{"anchor":"unchanged"}\n',
        "sec-egress-rate-state.json": b'{"schema_version":1}\n',
        ".sec-egress-rate.lock": b"",
        "sec-outbound-audit.jsonl": b'{"outcome":"sent"}\n',
        "sec-outbound-audit.jsonl.1": b'{"outcome":"older"}\n',
    }
    before: dict[str, tuple[bytes, int]] = {}
    for name, payload in artifacts.items():
        path = diagnostics / name
        path.write_bytes(payload)
        path.chmod(0o644)
        before[name] = (path.read_bytes(), path.stat().st_mtime_ns)

    result = us_sec.harden_sec_recovery_file_permissions(tmp_path)

    assert set(result["hardened"]) == set(artifacts)
    for name, (payload, modified_at_ns) in before.items():
        path = diagnostics / name
        expected_mode = 0o660 if name == ".sec-egress-rate.lock" else 0o640
        assert path.stat().st_mode & 0o777 == expected_mode
        assert path.read_bytes() == payload
        assert path.stat().st_mtime_ns == modified_at_ns


def test_startup_hardening_sets_auditor_group_without_opening_world_access(
    monkeypatch, tmp_path: Path
):
    diagnostics = tmp_path / "diagnostics"
    diagnostics.mkdir()
    state = diagnostics / "sec-outbound-state.json"
    state.write_text('{"anchor":"unchanged"}\n', encoding="utf-8")
    state.chmod(0o644)
    monkeypatch.setenv("SEC_RECOVERY_FILE_GID", str(os.getgid()))

    us_sec.harden_sec_recovery_file_permissions(tmp_path)

    assert state.stat().st_gid == os.getgid()
    assert state.stat().st_mode & 0o777 == 0o640


def test_startup_hardening_rejects_symlinked_recovery_artifact(tmp_path: Path):
    diagnostics = tmp_path / "diagnostics"
    diagnostics.mkdir()
    target = tmp_path / "outside.json"
    target.write_text("{}", encoding="utf-8")
    (diagnostics / "sec-outbound-state.json").symlink_to(target)

    with pytest.raises(OSError, match="must not be a symlink"):
        us_sec.harden_sec_recovery_file_permissions(tmp_path)


def _raw_ticker_map(count: int) -> dict[str, dict[str, object]]:
    return {
        str(index): {
            "ticker": f"T{index}",
            "title": f"Company {index}",
            "cik_str": index + 1,
        }
        for index in range(count)
    }


def test_exchange_ticker_map_payload_is_normalized_for_existing_cache_contract():
    mapping = us_sec._parse_company_ticker_map(
        {
            "fields": ["cik", "name", "ticker", "exchange"],
            "data": [
                [789019, "MICROSOFT CORP", "MSFT", "Nasdaq"],
                [320193, "Apple Inc.", "aapl", "Nasdaq"],
                [None, "Broken", "BAD", "NYSE"],
            ],
        }
    )

    assert mapping == {
        "MSFT": {
            "ticker": "MSFT",
            "title": "MICROSOFT CORP",
            "cik": "0000789019",
        },
        "AAPL": {
            "ticker": "AAPL",
            "title": "Apple Inc.",
            "cik": "0000320193",
        },
    }


def test_both_supported_ticker_map_routes_share_endpoint_class():
    assert (
        us_sec._sec_endpoint_class(
            "https://www.sec.gov/files/company_tickers_exchange.json"
        )
        == "ticker_map"
    )
    assert (
        us_sec._sec_endpoint_class("https://www.sec.gov/files/company_tickers.json")
        == "ticker_map"
    )


def test_one_entry_ticker_cache_is_rejected_and_replaced(monkeypatch, tmp_path: Path):
    path = tmp_path / "company_tickers.json"
    path.write_text(
        json.dumps({"AAPL": {"ticker": "AAPL", "title": "AAPL", "cik": "0000320193"}}),
        encoding="utf-8",
    )
    calls = 0

    def fake_request(url):
        nonlocal calls
        calls += 1
        return _raw_ticker_map(us_sec._SEC_TICKER_MAP_MIN_ENTRIES)

    monkeypatch.setattr(us_sec, "_cache_path", lambda: path)
    monkeypatch.setattr(us_sec, "_request_json", fake_request)

    mapping = us_sec._ensure_company_ticker_map()

    assert calls == 1
    assert len(mapping) == us_sec._SEC_TICKER_MAP_MIN_ENTRIES
    assert len(json.loads(path.read_text(encoding="utf-8"))) == us_sec._SEC_TICKER_MAP_MIN_ENTRIES


def test_companyfacts_file_cache_avoids_repeat_download(monkeypatch, tmp_path: Path):
    path = tmp_path / "CIK0000320193.json"
    payload = {"cik": 320193, "facts": {"us-gaap": {"Assets": {"units": {}}}}}
    calls = 0

    def fake_request(url):
        nonlocal calls
        calls += 1
        return payload

    monkeypatch.setattr(us_sec, "_companyfacts_cache_path", lambda cik: path)
    monkeypatch.setattr(us_sec, "_request_json", fake_request)

    assert us_sec._request_companyfacts("0000320193") == payload
    assert us_sec._request_companyfacts("0000320193") == payload
    assert calls == 1


def test_stale_companyfacts_cache_survives_rate_threshold(monkeypatch, tmp_path: Path):
    path = tmp_path / "CIK0000320193.json"
    payload = {"cik": 320193, "facts": {"us-gaap": {"Assets": {"units": {}}}}}
    path.write_text(json.dumps(payload), encoding="utf-8")
    monkeypatch.setattr(us_sec, "_companyfacts_cache_path", lambda cik: path)
    monkeypatch.setattr(us_sec, "_SEC_COMPANYFACTS_CACHE_TTL_SECONDS", 0.0)
    monkeypatch.setattr(
        us_sec,
        "_request_json",
        lambda url: (_ for _ in ()).throw(
            us_sec.SecRateLimitError("threshold", retry_after_seconds=600)
        ),
    )

    assert us_sec._request_companyfacts("0000320193") == payload
