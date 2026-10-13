from __future__ import annotations


def patch_bundle_build_history_append(monkeypatch, captured: list[dict]):
    monkeypatch.setattr(
        "service.app.append_bundle_build_history",
        lambda entry: captured.append(entry),
    )
