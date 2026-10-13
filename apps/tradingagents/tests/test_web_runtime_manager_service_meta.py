from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime_manager_api import build_manager_meta


def test_manager_api_builds_service_meta_payload(monkeypatch):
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

    assert meta["defaults"]["market_profile"] == "auto"
    assert meta["announcements"] == [{"title": "notice"}]
    assert meta["queue_length"] == 2
