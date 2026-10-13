"""Non-secret model/runtime option metadata.

Request-time environment mutation was removed; credentials enter through the
startup owner-file loader, while per-run non-secret options stay in the request.
"""

from __future__ import annotations

import os
import time
from typing import Any, Callable, Optional

import requests


RESEARCH_DEPTH_OPTIONS = [
    {"label": "얕게", "description": "빠른 조사, 적은 토론 라운드", "value": 1},
    {"label": "보통", "description": "균형 잡힌 토론과 전략 깊이", "value": 3},
    {"label": "깊게", "description": "종합적인 조사와 리스크 논의", "value": 5},
]
OUTPUT_LANGUAGE_OPTIONS = [
    "Korean",
    "English",
    "Chinese",
    "Japanese",
    "Hindi",
    "Spanish",
    "Portuguese",
    "French",
    "German",
    "Arabic",
    "Russian",
    "__custom__",
]
PROVIDER_OPTIONS = [
    {"label": "OpenAI", "provider": "openai", "backend_url": "https://api.openai.com/v1"},
    {"label": "Google", "provider": "google", "backend_url": None},
    {"label": "Anthropic", "provider": "anthropic", "backend_url": "https://api.anthropic.com/"},
    {"label": "xAI", "provider": "xai", "backend_url": "https://api.x.ai/v1"},
    {"label": "DeepSeek", "provider": "deepseek", "backend_url": "https://api.deepseek.com"},
    {"label": "Qwen (International)", "provider": "qwen", "backend_url": "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"},
    {"label": "Qwen (China)", "provider": "qwen-cn", "backend_url": "https://dashscope.aliyuncs.com/compatible-mode/v1"},
    {"label": "GLM / Z.AI (International)", "provider": "glm", "backend_url": "https://api.z.ai/api/paas/v4/"},
    {"label": "GLM / BigModel (China)", "provider": "glm-cn", "backend_url": "https://open.bigmodel.cn/api/paas/v4/"},
    {"label": "MiniMax (Global)", "provider": "minimax", "backend_url": "https://api.minimax.io/v1"},
    {"label": "MiniMax (China)", "provider": "minimax-cn", "backend_url": "https://api.minimaxi.com/v1"},
    {"label": "OpenRouter", "provider": "openrouter", "backend_url": "https://openrouter.ai/api/v1"},
    # Added by upstream 0.3.1's OpenAI-compatible provider registry.
    {"label": "Mistral", "provider": "mistral", "backend_url": "https://api.mistral.ai/v1"},
    {"label": "Kimi / Moonshot", "provider": "kimi", "backend_url": "https://api.moonshot.ai/v1"},
    {"label": "Groq", "provider": "groq", "backend_url": "https://api.groq.com/openai/v1"},
    {"label": "NVIDIA NIM", "provider": "nvidia", "backend_url": "https://integrate.api.nvidia.com/v1"},
    {"label": "OpenAI-compatible (custom)", "provider": "openai_compatible", "backend_url": None},
    {"label": "Amazon Bedrock", "provider": "bedrock", "backend_url": None},
    {"label": "Azure OpenAI", "provider": "azure", "backend_url": None},
    {"label": "Ollama", "provider": "ollama", "backend_url": None},
]
PROVIDER_METADATA = {item["provider"]: item for item in PROVIDER_OPTIONS}


def default_backend_url(provider: str) -> Optional[str]:
    meta = PROVIDER_METADATA.get(provider)
    if not meta:
        return None
    if provider == "ollama":
        return os.environ.get("OLLAMA_BASE_URL") or "http://localhost:11434/v1"
    return meta["backend_url"]


def build_runtime_model_options(
    provider: str,
    mode: str,
    *,
    get_model_options_fn: Callable[[str, str], list[tuple[str, str]]],
    fetch_openrouter_models_fn: Callable[[], list[tuple[str, str]]],
) -> list[dict[str, str]]:
    if provider == "openrouter":
        options = fetch_openrouter_models_fn()[:5]
        options.append(("Custom model ID", "custom"))
        return [{"label": label, "value": value} for label, value in options]
    if provider == "azure":
        return [{"label": "Custom deployment name", "value": "custom"}]
    options = get_model_options_fn(provider, mode)
    return [{"label": label, "value": value} for label, value in options]


def fetch_openrouter_models(
    openrouter_cache: dict[str, Any],
    *,
    requests_get: Callable[..., Any] = requests.get,
    now_fn: Callable[[], float] = time.time,
) -> list[tuple[str, str]]:
    current_time = now_fn()
    if current_time - openrouter_cache["fetched_at"] < 900 and openrouter_cache["models"]:
        return openrouter_cache["models"]
    try:
        response = requests_get("https://openrouter.ai/api/v1/models", timeout=10)
        response.raise_for_status()
        models = response.json().get("data", [])
        parsed = [(item.get("name") or item["id"], item["id"]) for item in models]
        openrouter_cache.update({"fetched_at": current_time, "models": parsed})
        return parsed
    except Exception:
        fallback = [("Custom model ID", "custom")]
        openrouter_cache.update({"fetched_at": current_time, "models": fallback})
        return fallback
