from tradingagents.dataflows import korea_sources

from .korea_sources_policy_test_support import stub_policy_source_wrappers


def test_fetch_korean_policy_feeds_doubles_limit_for_ecos_wrapper(monkeypatch):
    limits: dict[str, int] = {}

    def capture(name: str):
        def _wrapped(*, limit=5):
            limits[name] = limit
            return name

        return _wrapped

    stub_policy_source_wrappers(
        monkeypatch,
        bok=capture("bok"),
        ecos=capture("ecos"),
        mofe=capture("mofe"),
        motie=capture("motie"),
    )

    korea_sources.fetch_korean_policy_feeds("2026-05-30", limit_per_source=3)

    assert limits == {"bok": 3, "ecos": 6, "mofe": 3, "motie": 3}
