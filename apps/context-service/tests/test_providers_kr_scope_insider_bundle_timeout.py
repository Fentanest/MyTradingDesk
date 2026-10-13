from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_bundle_uses_shorter_insider_activity_timeout(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch)
    monkeypatch.setattr(kr_provider, "get_domestic_price_snapshot_ls", lambda *args, **kwargs: "")

    captured_kwargs: dict[str, object] = {}

    def fake_insider(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "get_normalized_insider_activity_dart", fake_insider)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert captured_kwargs["include_major_shareholders"] is False
    assert captured_kwargs["max_items"] == 4
    assert captured_kwargs["request_timeout_seconds"] == 4.0
