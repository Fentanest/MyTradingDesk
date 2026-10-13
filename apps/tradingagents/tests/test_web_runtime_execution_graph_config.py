from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime_execution import build_runtime_graph_config


def test_build_runtime_graph_config_respects_request_overrides():
    config = build_runtime_graph_config(
        {
            "research_depth": 4,
            "quick_model": "gpt-fast",
            "deep_model": "gpt-deep",
            "backend_url": "http://llm.internal/v1",
            "llm_provider": "openai",
            "google_thinking_level": "high",
            "openai_reasoning_effort": "medium",
            "anthropic_effort": "low",
            "output_language": "ko",
            "checkpoint_enabled": True,
            "market_profile": "kr",
        },
        default_config=DEFAULT_CONFIG,
    )

    assert config["max_debate_rounds"] == 4
    assert config["max_risk_discuss_rounds"] == 4
    assert config["quick_think_llm"] == "gpt-fast"
    assert config["deep_think_llm"] == "gpt-deep"
    assert config["backend_url"] == "http://llm.internal/v1"
    assert config["llm_provider"] == "openai"
    assert config["google_thinking_level"] == "high"
    assert config["openai_reasoning_effort"] == "medium"
    assert config["anthropic_effort"] == "low"
    assert config["output_language"] == "ko"
    assert config["checkpoint_enabled"] is True
    assert config["market_profile"] == "kr"
