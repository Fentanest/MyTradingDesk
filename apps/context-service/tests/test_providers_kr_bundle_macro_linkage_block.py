from __future__ import annotations

from kr_macro_linkage_bundle_support import (
    POLICY_FEED_MARKER,
    US_MACRO_LINKAGE_MARKER,
    build_kr_bundle_with_macro_linkage_markers,
)


def test_build_kr_bundle_exposes_us_macro_linkage_block_to_news_analyst(monkeypatch):
    bundle = build_kr_bundle_with_macro_linkage_markers(monkeypatch)

    news_blocks = bundle["analyst_blocks"]["news"]

    assert news_blocks["us_macro_linkage_block"] == US_MACRO_LINKAGE_MARKER
    # macro_catalysts 에는 링키지를 합치지 않는다. news_analyst 가 링키지를 전용
    # 섹션으로 따로 인쇄하므로, 합치면 같은 표·통계가 프롬프트에 두 번 실린다.
    assert news_blocks["macro_catalysts"] == POLICY_FEED_MARKER
    assert US_MACRO_LINKAGE_MARKER not in news_blocks["macro_catalysts"]
    assert news_blocks["policy_feed_block"] == POLICY_FEED_MARKER
    assert bundle["source_timings_ms"]["us_macro_linkage"] >= 0
