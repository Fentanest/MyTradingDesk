from __future__ import annotations

import pytest

import tradingagents.web.runtime as runtime_module
from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_submit import build_submitted_run


def _submit(ticker: str) -> AnalysisRun:
    return build_submitted_run(
        {
            "ticker": ticker,
            "analysts": ["market"],
            "llm_provider": "openai",
            "quick_model": "gpt-fast",
            "deep_model": "gpt-deep",
        },
        analysis_run_cls=AnalysisRun,
        analyst_options=[{"value": "market"}],
        analyst_order=["market"],
        provider_metadata={"openai": {"label": "OpenAI"}},
        default_config=DEFAULT_CONFIG,
        normalize_ticker_symbol_fn=lambda raw: raw.strip().upper(),
        detect_asset_type_fn=lambda _ticker: "stock",
        default_backend_url_fn=lambda _provider: None,
        run_id_factory=lambda: "run-ticker-check",
        now_fn=lambda: runtime_module.datetime(2026, 5, 30, 9, 0, 0),
    )


@pytest.mark.parametrize("bad_ticker", [".", "..", "---", "..."])
def test_build_submitted_run_rejects_dot_and_punctuation_only_tickers(
    bad_ticker: str,
) -> None:
    with pytest.raises(ValueError, match="unsupported characters"):
        _submit(bad_ticker)


@pytest.mark.parametrize("good_ticker", ["GC=F", "005930.KS", "BRK.B"])
def test_build_submitted_run_accepts_valid_alphanumeric_tickers(
    good_ticker: str,
) -> None:
    run = _submit(good_ticker)
    assert run.ticker == good_ticker
