from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime_manager_api import build_manager_meta


def test_manager_api_builds_provider_meta_payload(monkeypatch):
    monkeypatch.setenv("OPENAI_API_KEY", "sk-test")
    monkeypatch.setenv("OLLAMA_BASE_URL", "http://remote-ollama:11434/v1")

    meta = build_manager_meta(
        provider_options=[
            {"label": "OpenAI", "provider": "openai", "backend_url": None},
            {"label": "Ollama", "provider": "ollama", "backend_url": None},
        ],
        provider_api_key_env={"openai": "OPENAI_API_KEY", "ollama": ""},
        analyst_options=[{"label": "Market", "value": "market"}],
        research_depth_options=[{"label": "3", "value": 3}],
        output_language_options=[{"label": "한국어", "value": "ko"}],
        default_config=DEFAULT_CONFIG,
        queue_length=2,
        build_model_options_fn=lambda provider, mode: [{"label": f"{provider}-{mode}", "value": mode}],
        get_api_key_env_fn=lambda provider: {"openai": "OPENAI_API_KEY", "ollama": None}.get(provider),
        fetch_announcements_fn=lambda: [{"title": "notice"}],
    )

    assert meta["providers"][0]["env_var"] == "OPENAI_API_KEY"
    assert meta["providers"][0]["models"]["quick"] == [{"label": "openai-quick", "value": "quick"}]
    assert meta["providers"][1]["backend_url"] == "http://remote-ollama:11434/v1"
    assert meta["env_status"]["OPENAI_API_KEY"] is True
    assert meta["env_status"]["OLLAMA_BASE_URL"] is True
