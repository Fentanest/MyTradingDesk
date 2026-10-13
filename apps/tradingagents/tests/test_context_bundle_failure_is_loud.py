"""번들 페치 실패는 조용히 넘어가면 안 된다.

실측 사고(run aadf90a32a74, 2026-07-28): 콜드 캐시 KR 번들 빌드가 73.5초 걸렸는데
클라이언트 타임아웃이 45초였다. `except Exception: return None` 이 사유를 통째로
삼켰고, 애널리스트 4종은 live tool 을 하나도 안 쓰는 이 포크에서 **데이터 0 인 채로**
그래프를 끝까지 돌려 LLM 10회·107k 토큰을 태우고 모든 절이 "데이터 없음"인
보고서를 만들었다.

실측 모집단은 `scope=bundle & market=kr` 이다(`build_kind=force_refresh` 로 필터하면
`company_overview` 같은 빠른 하위 스코프 빌드가 분모에 섞여 비율이 3배 희석된다).
과거 135건: 중앙 13.3s / p90 57.9s / p95 66.8s / 최대 104.8s — 45초는 그중
**27건(20.0%)** 을 잘라냈다. 5번에 1번꼴로 조용히 빈 보고서가 나오고 있었다.
"""

from __future__ import annotations

import pytest
import requests

from tradingagents import context_service
from tradingagents.web.runtime_graph_run import (
    ContextBundleUnavailableError,
    allow_empty_context_bundle,
)


# --------------------------------------------------------------------------
# 타임아웃 기본값과 env 오버라이드
# --------------------------------------------------------------------------


def test_default_timeout_covers_the_observed_worst_case(monkeypatch):
    """관측 최대 콜드 빌드 104.8초를 덮어야 한다."""
    monkeypatch.delenv("CONTEXT_SERVICE_TIMEOUT_SECONDS", raising=False)

    assert context_service.context_bundle_timeout_seconds() > 104.8


def test_timeout_is_overridable_by_env(monkeypatch):
    monkeypatch.setenv("CONTEXT_SERVICE_TIMEOUT_SECONDS", "300")

    assert context_service.context_bundle_timeout_seconds() == 300


@pytest.mark.parametrize("bad", ["", "abc", "0", "-5"])
def test_unusable_env_values_fall_back_to_the_default(monkeypatch, bad):
    """0/음수를 그대로 쓰면 requests 가 즉시 끊어 모든 런이 빈 번들이 된다."""
    monkeypatch.setenv("CONTEXT_SERVICE_TIMEOUT_SECONDS", bad)

    assert (
        context_service.context_bundle_timeout_seconds()
        == context_service.DEFAULT_TIMEOUT_SECONDS
    )


def test_the_configured_timeout_actually_reaches_requests(monkeypatch):
    """값을 읽기만 하고 requests 에 안 넘기면 아무 효과가 없다."""
    seen = {}

    def fake_get(url, **kwargs):
        seen["timeout"] = kwargs.get("timeout")
        raise requests.Timeout("too slow")

    monkeypatch.setenv("CONTEXT_SERVICE_TIMEOUT_SECONDS", "222")
    monkeypatch.setattr(context_service.requests, "get", fake_get)

    context_service.fetch_context_bundle_with_error(
        ticker="000660.KS", market_profile="kr", analysis_date="2026-07-28"
    )

    assert seen["timeout"] == 222


# --------------------------------------------------------------------------
# 실패 사유가 호출측까지 도달하는가
# --------------------------------------------------------------------------


def _fail_with(monkeypatch, exc):
    def fake_get(url, **kwargs):
        raise exc

    monkeypatch.setattr(context_service.requests, "get", fake_get)


def test_timeout_reports_a_reason_that_names_the_timeout(monkeypatch):
    _fail_with(monkeypatch, requests.Timeout("too slow"))

    bundle, reason = context_service.fetch_context_bundle_with_error(
        ticker="000660.KS", market_profile="kr", analysis_date="2026-07-28"
    )

    assert bundle is None
    assert reason is not None
    # 사유를 읽고 바로 조치할 수 있어야 한다 — 노브 이름이 들어가야 한다.
    assert "CONTEXT_SERVICE_TIMEOUT_SECONDS" in reason


def test_connection_error_reports_the_exception_type(monkeypatch):
    _fail_with(monkeypatch, requests.ConnectionError("dns is down"))

    bundle, reason = context_service.fetch_context_bundle_with_error(
        ticker="000660.KS", market_profile="kr", analysis_date="2026-07-28"
    )

    assert bundle is None
    assert "ConnectionError" in reason and "dns is down" in reason


def test_non_dict_payload_is_reported_not_silently_dropped(monkeypatch):
    class Resp:
        def raise_for_status(self):
            return None

        def json(self):
            return ["not", "a", "dict"]

    monkeypatch.setattr(context_service.requests, "get", lambda url, **kw: Resp())

    bundle, reason = context_service.fetch_context_bundle_with_error(
        ticker="000660.KS", market_profile="kr", analysis_date="2026-07-28"
    )

    assert bundle is None
    assert reason is not None and "list" in reason


def test_success_reports_no_reason(monkeypatch):
    class Resp:
        def raise_for_status(self):
            return None

        def json(self):
            return {"status": "ok", "analyst_blocks": {"market": "x"}}

    monkeypatch.setattr(context_service.requests, "get", lambda url, **kw: Resp())

    bundle, reason = context_service.fetch_context_bundle_with_error(
        ticker="000660.KS", market_profile="kr", analysis_date="2026-07-28"
    )

    assert reason is None
    assert bundle["status"] == "ok"


def test_the_thin_wrapper_keeps_the_old_contract(monkeypatch):
    """기존 호출측(CLI, trading_graph)은 dict|None 만 기대한다."""
    _fail_with(monkeypatch, requests.Timeout("too slow"))

    assert (
        context_service.fetch_context_bundle(
            ticker="000660.KS", market_profile="kr", analysis_date="2026-07-28"
        )
        is None
    )


# --------------------------------------------------------------------------
# 빈 번들로는 그래프를 시작하지 않는다
# --------------------------------------------------------------------------


def test_empty_bundle_is_disallowed_by_default(monkeypatch):
    monkeypatch.delenv("TRADINGAGENTS_ALLOW_EMPTY_BUNDLE", raising=False)

    assert allow_empty_context_bundle() is False


@pytest.mark.parametrize("truthy", ["1", "true", "TRUE", "yes", "on"])
def test_the_escape_hatch_opens_on_explicit_optin(monkeypatch, truthy):
    monkeypatch.setenv("TRADINGAGENTS_ALLOW_EMPTY_BUNDLE", truthy)

    assert allow_empty_context_bundle() is True


@pytest.mark.parametrize("falsy", ["0", "false", "no", "off", "", "  "])
def test_ambiguous_values_stay_closed(monkeypatch, falsy):
    monkeypatch.setenv("TRADINGAGENTS_ALLOW_EMPTY_BUNDLE", falsy)

    assert allow_empty_context_bundle() is False


def test_the_error_is_a_runtime_error_so_fail_run_records_it():
    """`fail_run` 은 Exception 을 잡아 run.status='failed' 로 만든다.

    RunCancelledError 를 상속하면 '사용자 취소'로 잘못 분류된다.
    """
    from tradingagents.web.runtime_model import RunCancelledError

    assert issubclass(ContextBundleUnavailableError, RuntimeError)
    assert not issubclass(ContextBundleUnavailableError, RunCancelledError)
