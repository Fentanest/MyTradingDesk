"""국장 번들은 해외 와이어를 국내 매체와 **분리해서** 싣는다.

종전 국장 headlines 는 Naver 금융 뉴스 하나뿐이었고, 심리 애널리스트 쪽에는
"국장에는 별도 Yahoo/글로벌 스트림이 없다"는 플레이스홀더까지 박혀 있었다.
그런데 실측(000660.KS, 2026-07-29 2Q 잠정실적)에서 야후는 이 티커에 10건을
정상 반환했고, 국내 5건이 전부 "사상 최대 실적"인 동안 로이터는
"misses forecasts" 로 나갔다. 두 소스를 병합하면 바로 이 대비가 사라지므로,
분리 보존이 이 기능의 핵심 계약이다.
"""

from __future__ import annotations

from kr_global_wire_bundle_support import (
    DOMESTIC_MEDIA_MARKER,
    GLOBAL_WIRE_MARKER,
    build_kr_bundle_with_global_wire_markers,
)


def test_news_analyst_gets_global_wire_as_its_own_block(monkeypatch):
    bundle = build_kr_bundle_with_global_wire_markers(monkeypatch)

    news_blocks = bundle["analyst_blocks"]["news"]

    assert news_blocks["global_wire_news_block"] == GLOBAL_WIRE_MARKER
    # 국내 매체 블록에 섞이면 논조 대비가 사라진다.
    assert news_blocks["domestic_media_block"] == DOMESTIC_MEDIA_MARKER
    assert GLOBAL_WIRE_MARKER not in news_blocks["domestic_media_block"]


def test_sentiment_analyst_gets_global_wire_separately(monkeypatch):
    bundle = build_kr_bundle_with_global_wire_markers(monkeypatch)

    sentiment_blocks = bundle["analyst_blocks"]["sentiment"]

    assert sentiment_blocks["global_wire_news_block"] == GLOBAL_WIRE_MARKER
    assert GLOBAL_WIRE_MARKER not in sentiment_blocks["domestic_media_block"]


def test_company_catalysts_carry_both_framings(monkeypatch):
    """catalyst 요약은 공시+국내+와이어를 모두 봐야 촉매를 놓치지 않는다."""
    bundle = build_kr_bundle_with_global_wire_markers(monkeypatch)

    company_catalysts = bundle["analyst_blocks"]["news"]["company_catalysts"]

    assert DOMESTIC_MEDIA_MARKER in company_catalysts
    assert GLOBAL_WIRE_MARKER in company_catalysts


def test_global_wire_is_a_registered_headline_source(monkeypatch):
    bundle = build_kr_bundle_with_global_wire_markers(monkeypatch)

    headlines_panel = bundle["panels"]["headlines"]
    names = {source["source"] for source in headlines_panel["sources"]}

    assert "해외 와이어 (Yahoo Finance)" in names
    assert bundle["source_timings_ms"]["global_wire_news"] >= 0
    # 데스크 패널에서는 두 소스를 함께 읽을 수 있어야 한다.
    assert DOMESTIC_MEDIA_MARKER in headlines_panel["markdown"]
    assert GLOBAL_WIRE_MARKER in headlines_panel["markdown"]


def test_wire_failure_does_not_break_the_news_group(monkeypatch):
    """와이어가 비어도 국내 매체가 살아 있으면 news 그룹은 계속 쓸 수 있어야 한다."""
    bundle = build_kr_bundle_with_global_wire_markers(monkeypatch, global_wire="")

    assert bundle["source_status"]["news"] != "missing"
    assert bundle["analyst_blocks"]["news"]["domestic_media_block"] == DOMESTIC_MEDIA_MARKER
