from __future__ import annotations

import tradingagents.web.runtime as runtime_module
from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_submit import build_submitted_run


def test_runtime_submit_helper_normalizes_crypto_request_and_defaults(monkeypatch):
    monkeypatch.setenv("TRADINGAGENTS_MARKET_PROFILE", "kr")

    run = build_submitted_run(
        {
            "ticker": "BTC",
            "analysts": ["fundamentals", "market", "news"],
            "llm_provider": "openai",
            "quick_model": "gpt-fast",
            "deep_model": "gpt-deep",
        },
        analysis_run_cls=AnalysisRun,
        analyst_options=[{"value": "market"}, {"value": "fundamentals"}, {"value": "news"}],
        analyst_order=["market", "fundamentals", "news"],
        provider_metadata={"openai": {"label": "OpenAI"}},
        default_config=DEFAULT_CONFIG,
        normalize_ticker_symbol_fn=lambda ticker: ticker.upper(),
        detect_asset_type_fn=lambda ticker: "crypto" if ticker == "BTC" else "stock",
        default_backend_url_fn=lambda _provider: None,
        run_id_factory=lambda: "run-crypto",
        now_fn=lambda: runtime_module.datetime(2026, 5, 30, 9, 0, 0),
    )

    assert run.run_id == "run-crypto"
    assert run.ticker == "BTC"
    assert run.asset_type == "crypto"
    assert run.request["ticker"] == "BTC"
    assert run.request["asset_type"] == "crypto"
    assert run.request["analysts"] == ["market", "news"]
    assert run.selected_analysts == ["market", "news"]
    assert run.request["analysis_date"] == "2026-05-30"
    assert run.request["market_profile"] == "kr"
    assert "persist_env" not in run.request
    assert run.request["clear_checkpoints"] is False
    assert run.request["checkpoint_enabled"] == bool(DEFAULT_CONFIG["checkpoint_enabled"])
