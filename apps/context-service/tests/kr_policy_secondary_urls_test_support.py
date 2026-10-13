from __future__ import annotations

from service.providers.adapters import kr_policy


def render_policy_feeds_without_secondary_urls(monkeypatch) -> tuple[str, dict[str, list[bool]]]:
    captured: dict[str, list[bool]] = {"mofe": [], "motie": []}

    def fake_bok(**kwargs):
        return "## BOK\n- one"

    def fake_ecos(**kwargs):
        return "## ECOS\n- two"

    def fake_mofe(**kwargs):
        captured["mofe"].append(bool(kwargs.get("allow_secondary_urls")))
        return "## MOFE\n- three"

    def fake_motie(**kwargs):
        captured["motie"].append(bool(kwargs.get("allow_secondary_urls")))
        return "## MOTIE\n- four"

    monkeypatch.setattr(kr_policy, "fetch_bok_monetary_policy_updates", fake_bok)
    monkeypatch.setattr(kr_policy, "fetch_bok_ecos_key_statistics", fake_ecos)
    monkeypatch.setattr(kr_policy, "fetch_mofe_press_releases", fake_mofe)
    monkeypatch.setattr(kr_policy, "fetch_motie_press_releases", fake_motie)

    rendered = kr_policy.fetch_korean_policy_feeds(
        "2026-05-23",
        limit_per_source=2,
        include_ecos=False,
        include_motie=True,
        allow_secondary_urls=False,
    )
    return rendered, captured
