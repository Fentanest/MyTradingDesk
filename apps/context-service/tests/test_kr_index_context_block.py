"""지수 컨텍스트 블록 — 벤치마크 + 업종 + SOX.

시장 애널리스트가 매번 "KOSPI 지수·반도체 섹터 지수 동향 없음 -> 시스템적 위험 vs
종목 고유 요인 구분 불가"를 신뢰도 하락 사유로 적었다. 여기서 지키는 계약은
그 판단에 필요한 세 조각(벤치마크 / 업종 / 글로벌 반도체 사이클)이 실제로 실리는가다.
"""

from __future__ import annotations

from kr_index_context_test_support import (
    SOX_SNAPSHOT,
    patch_index_sources,
    render_index_context,
)

from service.providers.adapters import kr_index


def test_benchmark_and_sector_are_both_printed(monkeypatch):
    rendered = render_index_context(monkeypatch)

    assert "코스피 (KOSPI)" in rendered
    assert "-11.18%" in rendered
    assert "KRX 반도체 (KSIC 2612)" in rendered
    assert "-13.92%" in rendered


def test_sox_is_attached_for_semiconductor_names(monkeypatch):
    rendered = render_index_context(monkeypatch)

    assert "SOX (Philadelphia Semiconductor Index)" in rendered
    assert f"{SOX_SNAPSHOT['close']:,.2f}" in rendered
    # 미국 종가는 이미 끝난 국장 세션이 아니라 다음 세션에 선행한다.
    assert "leads the next" in rendered


def test_sox_is_not_fetched_for_non_semiconductor_names(monkeypatch):
    calls = patch_index_sources(monkeypatch)
    rendered = kr_index.fetch_kr_index_context(
        "000660.KS", "2026-07-29", industry_code="6411"
    )

    assert calls["sox"] == 0
    assert "SOX" not in rendered
    assert "KRX 은행" in rendered


def test_unmapped_industry_falls_back_to_the_leaderboard(monkeypatch):
    rendered = render_index_context(monkeypatch, industry_code=None)

    assert "Sector index not mapped" in rendered
    # 틀린 업종을 붙이지 않는다.
    assert "KRX 반도체 (KSIC" not in rendered
    # 그래도 그날 업종 전반이 무너졌는지는 알 수 있어야 한다.
    assert "KRX sector leaderboard" in rendered
    assert "KRX 정보기술" in rendered


def test_leaderboard_shows_both_ends(monkeypatch):
    rendered = render_index_context(monkeypatch)

    # 가장 덜 빠진 쪽(헬스케어 -2.61)과 가장 많이 빠진 쪽(정보기술 -13.93)이 함께.
    assert "KRX 헬스케어: -2.61%" in rendered
    assert "KRX 정보기술: -13.93%" in rendered


def test_block_survives_a_total_index_outage(monkeypatch):
    rendered = render_index_context(monkeypatch, benchmark_rows=[], krx_rows=[])

    assert "Status: unavailable" in rendered


def test_attribution_intent_is_stated(monkeypatch):
    """블록만 실어두면 모델이 안 쓴다 — 무엇에 쓰라는 건지 함께 적는다."""
    rendered = render_index_context(monkeypatch)

    assert "separate systematic moves from stock-specific ones" in rendered


def test_unresolved_market_never_falls_back_to_kospi_benchmark(monkeypatch):
    patch_index_sources(monkeypatch)
    monkeypatch.setattr(kr_index, "resolve_korean_ticker_symbol", lambda t, d=None: "247540")
    asked = []
    original = kr_index.fetch_krx_index_rows

    def spy(api_id, *args, **kwargs):
        asked.append(api_id)
        return original(api_id, *args, **kwargs)

    monkeypatch.setattr(kr_index, "fetch_krx_index_rows", spy)
    rendered = kr_index.fetch_kr_index_context("247540", "2026-07-29", industry_code="2612")

    assert "kospi_dd_trd" not in asked and "kosdaq_dd_trd" not in asked
    assert "코스피 (KOSPI)" not in rendered
    assert "listing market not confirmed" in rendered


def test_unresolved_krx_code_keeps_no_suffix():
    from service.providers import kr_support

    out = kr_support._normalize_kr_context_ticker(
        "247540", "2026-07-29", ticker_resolver=lambda t, d: t
    )
    assert out == "247540"
