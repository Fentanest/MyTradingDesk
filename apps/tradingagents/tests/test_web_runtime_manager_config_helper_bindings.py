from __future__ import annotations

from tradingagents.web.runtime_manager_bindings import bind_runtime_manager_config_helpers


def test_runtime_manager_bindings_attach_config_helpers():
    class DummyManager:
        def __init__(self):
            self._openrouter_cache = {"models": ["cached"]}

    manager = DummyManager()
    bind_runtime_manager_config_helpers(
        manager,
        build_runtime_model_options_fn=lambda provider, mode, **kwargs: {
            "provider": provider,
            "mode": mode,
            "options_fn": kwargs["get_model_options_fn"],
            "fetch_fn": kwargs["fetch_openrouter_models_fn"],
        },
        default_backend_url_fn=lambda provider: f"https://{provider}.example",
        fetch_openrouter_models_fn=lambda cache: [("cached", str(cache["models"]))],
        get_model_options_fn=lambda provider, mode: [{"label": provider, "value": mode}],
    )

    assert manager._default_backend_url("openai") == "https://openai.example"
    assert manager._fetch_openrouter_models() == [("cached", "['cached']")]
    payload = manager._get_model_options("openrouter", "quick")
    assert payload["provider"] == "openrouter"
    assert payload["mode"] == "quick"
    assert payload["options_fn"]("demo", "deep") == [{"label": "demo", "value": "deep"}]
    assert payload["fetch_fn"]() == [("cached", "['cached']")]
