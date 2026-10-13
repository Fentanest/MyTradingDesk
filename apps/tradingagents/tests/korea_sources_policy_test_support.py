from tradingagents.dataflows import korea_sources


def stub_policy_source_wrappers(
    monkeypatch,
    *,
    bok=None,
    ecos=None,
    mofe=None,
    motie=None,
):
    monkeypatch.setattr(
        korea_sources,
        "fetch_bok_monetary_policy_updates",
        bok or (lambda *, limit=5: f"bok:{limit}"),
    )
    monkeypatch.setattr(
        korea_sources,
        "fetch_bok_ecos_key_statistics",
        ecos or (lambda *, limit=12: f"ecos:{limit}"),
    )
    monkeypatch.setattr(
        korea_sources,
        "fetch_mofe_press_releases",
        mofe or (lambda *, limit=5: f"mofe:{limit}"),
    )
    monkeypatch.setattr(
        korea_sources,
        "fetch_motie_press_releases",
        motie or (lambda *, limit=5: f"motie:{limit}"),
    )
