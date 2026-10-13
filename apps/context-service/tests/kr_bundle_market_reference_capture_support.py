from __future__ import annotations

from service.providers import kr as kr_provider


def install_kr_bundle_market_reference_capture_fakes(
    monkeypatch,
    captured: dict[str, str] | None = None,
):
    if captured is None:
        captured = {}

    monkeypatch.setattr(
        kr_provider,
        "get_domestic_price_snapshot_ls",
        lambda ticker, *args, **kwargs: captured.setdefault("snapshot", ticker) or "- snapshot",
    )
    monkeypatch.setattr(kr_provider, "get_market_snapshot_krx", lambda *args, **kwargs: "- snapshot")
    monkeypatch.setattr(
        kr_provider,
        "get_market_microstructure_overview",
        lambda ticker, *args, **kwargs: captured.setdefault("micro", ticker) or "- micro",
    )

    return captured
