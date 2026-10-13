from tradingagents.dataflows import korea_sources

from .korea_sources_policy_test_support import stub_policy_source_wrappers


def test_fetch_korean_policy_feeds_joins_source_wrappers_in_stable_order(monkeypatch):
    stub_policy_source_wrappers(
        monkeypatch,
        bok=lambda *, limit=5: "bok",
        ecos=lambda *, limit=12: "ecos",
        mofe=lambda *, limit=5: "mofe",
        motie=lambda *, limit=5: "motie",
    )

    result = korea_sources.fetch_korean_policy_feeds("2026-05-30", limit_per_source=3)

    assert result == "bok\n\necos\n\nmofe\n\nmotie"
