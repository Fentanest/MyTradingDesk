"""지수 컨텍스트는 **시장 애널리스트 블록**으로 간다.

KOSPI/KOSDAQ 시계열은 예전에도 번들 안에 있었지만 `us_macro_linkage_block`
(뉴스 애널리스트 전용)에만 실려 있어서, 정작 종목 급락을 해석해야 하는 시장
애널리스트는 볼 수 없었다. 라우팅이 이 기능의 핵심이다.
"""

from __future__ import annotations

from service.providers import kr as kr_provider

from kr_macro_linkage_scope_support import patch_kr_macro_linkage_scope_dependencies

INDEX_MARKER = "## KR index context\n- 코스피: 6,516.27 (-11.18%)\n- KRX 반도체: -13.92%"


def _build(monkeypatch, *, index_block: str = INDEX_MARKER):
    patch_kr_macro_linkage_scope_dependencies(
        monkeypatch,
        skip={"fetch_kr_index_context", "get_industry_code_dart"},
    )
    monkeypatch.setattr(
        kr_provider, "get_industry_code_dart", lambda *args, **kwargs: "2612"
    )
    monkeypatch.setattr(
        kr_provider, "fetch_kr_index_context", lambda *args, **kwargs: index_block
    )
    return kr_provider.build_kr_bundle("000660", "2026-07-29", scope="bundle")


def test_market_analyst_receives_the_index_block(monkeypatch):
    bundle = _build(monkeypatch)

    assert bundle["analyst_blocks"]["market"]["index_context_block"] == INDEX_MARKER
    assert bundle["source_timings_ms"]["index_context"] >= 0


def test_industry_code_is_resolved_and_passed_through(monkeypatch):
    captured: dict[str, object] = {}

    patch_kr_macro_linkage_scope_dependencies(
        monkeypatch,
        skip={"fetch_kr_index_context", "get_industry_code_dart"},
    )
    monkeypatch.setattr(
        kr_provider, "get_industry_code_dart", lambda *args, **kwargs: "2612"
    )

    def fake_index(ticker, curr_date=None, **kwargs):
        captured["ticker"] = ticker
        captured["industry_code"] = kwargs.get("industry_code")
        return INDEX_MARKER

    monkeypatch.setattr(kr_provider, "fetch_kr_index_context", fake_index)
    # KRX 해석이 성공한 경우(접미사 확정)를 가정한다.
    monkeypatch.setattr(kr_provider, "resolve_korean_ticker_symbol", lambda t, d=None: "000660.KS")
    kr_provider.build_kr_bundle("000660", "2026-07-29", scope="bundle")

    # 업종 코드를 못 넘기면 업종 지수를 못 붙인다.
    assert captured["industry_code"] == "2612"
    assert captured["ticker"] == "000660.KS"


def test_index_outage_does_not_kill_the_market_group(monkeypatch):
    bundle = _build(monkeypatch, index_block="")

    assert bundle["source_status"]["market"] != "missing"


def test_unresolved_krx_code_reaches_index_context_without_kospi_suffix(monkeypatch):
    """/api/context/kr/<6자리> -> build_kr_bundle: KRX 해석 실패여도 .KS 를 붙이지 않는다."""
    from service.providers.adapters import kr_index

    patch_kr_macro_linkage_scope_dependencies(
        monkeypatch,
        skip={"fetch_kr_index_context", "get_industry_code_dart"},
    )
    monkeypatch.setattr(kr_provider, "get_industry_code_dart", lambda *a, **k: "2612")
    monkeypatch.setattr(kr_provider, "resolve_korean_ticker_symbol", lambda t, d=None: t)
    monkeypatch.setattr(kr_index, "resolve_korean_ticker_symbol", lambda t, d=None: t)
    asked: list[str] = []

    def fake_rows(api_id, *args, **kwargs):
        asked.append(api_id)
        return [], "20260728", None

    monkeypatch.setattr(kr_index, "fetch_krx_index_rows", fake_rows)
    monkeypatch.setattr(kr_index, "_fetch_sox_snapshot", lambda *a, **k: None)
    monkeypatch.setattr(kr_provider, "fetch_kr_index_context", kr_index.fetch_kr_index_context)

    bundle = kr_provider.build_kr_bundle("247540", "2026-07-29", scope="bundle")

    assert "kospi_dd_trd" not in asked and "kosdaq_dd_trd" not in asked
    assert not str(bundle.get("ticker", "")).endswith(".KS")
