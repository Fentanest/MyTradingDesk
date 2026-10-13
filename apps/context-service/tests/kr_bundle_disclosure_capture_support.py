from __future__ import annotations

from service.providers import kr as kr_provider


def install_kr_bundle_disclosure_capture_fakes(
    monkeypatch,
    captured: dict[str, str] | None = None,
):
    if captured is None:
        captured = {}

    monkeypatch.setattr(
        kr_provider,
        "get_recent_disclosures_dart",
        lambda ticker, *args, **kwargs: captured.setdefault("dart", ticker) or "- dart",
    )
    monkeypatch.setattr(kr_provider, "fetch_korean_policy_feeds", lambda *args, **kwargs: "- policy")
    monkeypatch.setattr(
        kr_provider,
        "fetch_us_kr_macro_linkage",
        lambda *args, **kwargs: "- us_macro_linkage",
    )
    monkeypatch.setattr(
        kr_provider,
        "get_normalized_insider_activity_dart",
        lambda ticker, *args, **kwargs: captured.setdefault("insider", ticker) or "- insider",
    )

    return captured
