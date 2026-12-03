"""조회 실패와 자료 없음 구분·기간 귀속 (SW-P18-F5, Astra 차단 3건)."""

from __future__ import annotations

import pandas as pd
import pytest

from service.providers.adapters import kr_official, statement_history
from service.providers.adapters import statement_history_kr_dart as kr_dart

# ── 1) 성장률은 값의 실제 기간으로 표기 ───────────────────────────────────────

def _growth(values, failed=()):
    group = {
        "category": "growth",
        "periods": ["2025Q4", "2026Q1", "2026Q2"],
        "failed_periods": list(failed),
        "series": [{"label": "매출 성장률(QoQ)", "values": values}],
    }
    return statement_history.build_growth_change_markdown([group])["qoq"]


def test_growth_line_uses_period_of_the_value_and_flags_later_failure():
    # 반례: 2026Q2 조회 실패 → 종전 '+10.00% (2026Q2 기준)'.
    assert "- 매출 성장률(QoQ): +10.00% (2026Q1 기준) — 이후 2026Q2 조회 실패" in _growth([None, 10.0, None], ["2026Q2"])


def test_growth_line_latest_period_unchanged():
    # 대조: 최신 기간 값이 있으면 그대로 그 기간.
    assert _growth([None, 10.0, 5.0]).endswith("- 매출 성장률(QoQ): +5.00% (2026Q2 기준)")


# ── 2) 재무 값 접수번호와 고른 보고서 결속 ────────────────────────────────────

def _details(monkeypatch, *, selected: str, filed: list[str], values_no: str) -> str:
    monkeypatch.setenv("OPENDART_API_KEY", "dummy")
    monkeypatch.setattr(
        kr_official,
        "_find_latest_periodic_report",
        lambda *_a, **_k: {"report_nm": "사업보고서 (2023.12)", "rcept_dt": selected[:8], "rcept_no": selected, "period_rcept_nos": filed},
    )
    monkeypatch.setattr(kr_official, "_resolve_corp_meta", lambda *_a, **_k: {"corp_code": "00000000"})
    monkeypatch.setattr(
        kr_official,
        "_request_json",
        lambda *_a, **_k: {"list": [{"rcept_no": values_no, "sj_nm": "재무상태표", "account_nm": "자산총계", "thstrm_amount": "1000"}]},
    )
    return kr_official.get_financial_statement_details_dart("009150.KS", "2024-03-20")


def test_values_from_unknown_receipt_are_not_attributed(monkeypatch):
    # 반례: 새 접수번호가 공시 목록에서 동일 보고기간으로 확인되지 않았다.
    rendered = _details(monkeypatch, selected="20240312000001", filed=["20240312000001"], values_no="20240329000002")
    assert rendered.startswith("<OpenDART financial statements unconfirmed")
    assert "1000" not in rendered


def test_values_of_selected_or_same_report_filing_are_kept(monkeypatch):
    # 대조: 같은 접수번호면 그대로, 분석일까지 접수된 같은 보고서 원본이면 그 접수번호를 밝혀 싣는다.
    same = _details(monkeypatch, selected="20240329000002", filed=["20240329000002"], values_no="20240329000002")
    assert "자산총계 = 1000 KRW" in same and "Values receipt no" not in same
    original = _details(
        monkeypatch, selected="20240329000002", filed=["20240329000002", "20240312000001"], values_no="20240312000001"
    )
    assert "- Values receipt no: 20240312000001" in original and "자산총계 = 1000 KRW" in original


# ── 3) 조회 실패 ≠ 자료 없음 ───────────────────────────────────────────────

class _EmptyYahoo:
    income_stmt = balance_sheet = cashflow = pd.DataFrame()
    quarterly_income_stmt = quarterly_balance_sheet = quarterly_cashflow = pd.DataFrame()


def _kr_history(monkeypatch, fetch_result, yahoo):
    monkeypatch.setattr(kr_dart, "_resolve_corp_meta_or_raise", lambda _t: {"corp_code": "00000000"})
    monkeypatch.setattr(kr_dart, "_list_periodic_reports", lambda *_: [])
    monkeypatch.setattr(kr_dart, "_fetch_dart_period", lambda *_a: fetch_result)
    monkeypatch.setattr(statement_history.yf, "Ticker", yahoo)
    monkeypatch.setattr(statement_history, "yf_retry", lambda fn: fn())
    return statement_history.build_statement_history_groups("009150", curr_date="2026-10-20", market="kr")


def _yahoo_down(_ticker):
    raise OSError("network")


def test_history_total_fetch_failure_is_reported_as_failed(monkeypatch):
    # 반례: 과거 분석에서 DART 전부 조회 실패 → 상태 항목 유지.
    groups = _kr_history(monkeypatch, None, _yahoo_down)
    assert [(g["id"], g["status"]) for g in groups] == [("fetch_failed", "failed")]


def test_history_genuine_no_data_stays_empty(monkeypatch):
    # 대조: DART 무자료([]) → 자료 없음 [].
    assert _kr_history(monkeypatch, [], lambda _t: _EmptyYahoo()) == []


def _holdings(monkeypatch, responder):
    monkeypatch.setenv("OPENDART_API_KEY", "dummy")
    monkeypatch.setattr(kr_official, "_resolve_corp_meta", lambda *_a, **_k: {"corp_code": "00000000"})
    monkeypatch.setattr(kr_official, "_request_json", responder)
    return kr_official.get_normalized_insider_activity_dart("005930.KS", "2026-10-20")


def test_holdings_all_failed_is_unavailable_not_none_found(monkeypatch):
    def _timeout(*_a, **_k):
        raise kr_official.OpenDartRequestError("ReadTimeout")

    rendered = _holdings(monkeypatch, _timeout)
    assert rendered.startswith("<OpenDART insider activity unavailable")
    # 대조: 둘 다 정상 무자료면 '없음'.
    assert _holdings(monkeypatch, lambda *_a, **_k: {"status": "013", "list": None}).startswith(
        "<no OpenDART insider/shareholding activity found"
    )


def test_periodic_lookup_failure_is_not_no_report_and_not_cached(monkeypatch):
    monkeypatch.setenv("OPENDART_API_KEY", "dummy")
    monkeypatch.setattr(kr_official, "_resolve_corp_meta", lambda *_a, **_k: {"corp_code": "00000000"})
    calls = {"n": 0}

    def _flaky(*_a, **_k):
        calls["n"] += 1
        if calls["n"] == 1:
            raise kr_official.OpenDartRequestError("ReadTimeout")
        return {"status": "000", "page_no": 1, "total_page": 1, "total_count": 1,
                "list": [{"report_nm": "반기보고서 (2026.06)", "rcept_dt": "20260814", "rcept_no": "1"}]}

    monkeypatch.setattr(kr_official, "_request_json", _flaky)
    kr_official._find_latest_periodic_report_cached_raw.cache_clear()
    try:
        with pytest.raises(kr_official.OpenDartRequestError):
            kr_official._find_latest_periodic_report("009150.KS", "2026-10-20")
        # 일시 실패가 '보고서 없음'으로 캐시되지 않는다.
        assert kr_official._find_latest_periodic_report("009150.KS", "2026-10-20")["rcept_no"] == "1"
    finally:
        kr_official._find_latest_periodic_report_cached_raw.cache_clear()
