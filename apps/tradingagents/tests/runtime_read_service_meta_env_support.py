from __future__ import annotations


def seed_runtime_meta_env(monkeypatch) -> None:
    monkeypatch.setenv("OPENAI_API_KEY", "sk-test")
