from __future__ import annotations


def build_runtime_meta_provider_inputs():
    return {
        "provider_options": [
            {"label": "OpenAI", "provider": "openai", "backend_url": None},
        ],
        "provider_api_key_env": {"openai": "OPENAI_API_KEY"},
        "build_model_options_fn": lambda provider, mode: [
            {"label": f"{provider}-{mode}", "value": mode}
        ],
        "get_api_key_env_fn": lambda provider: {"openai": "OPENAI_API_KEY"}.get(provider),
    }
