from __future__ import annotations

from service.providers.adapters import kr_policy


def patch_policy_sources(monkeypatch) -> None:
    monkeypatch.setattr(kr_policy, "fetch_bok_monetary_policy_updates", lambda **kwargs: "## BOK\n- one")
    monkeypatch.setattr(kr_policy, "fetch_bok_ecos_key_statistics", lambda **kwargs: "## ECOS\n- two")
    monkeypatch.setattr(kr_policy, "fetch_mofe_press_releases", lambda **kwargs: "## MOFE\n- three")
    monkeypatch.setattr(kr_policy, "fetch_motie_press_releases", lambda **kwargs: "## MOTIE\n- four")
