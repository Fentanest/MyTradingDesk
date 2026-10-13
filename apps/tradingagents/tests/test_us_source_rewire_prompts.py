from __future__ import annotations

from .analyst_prompt_render_test_support import render_analyst_prompt


def test_us_news_prompt_receives_fred_prediction_markets_and_zq_as_separate_sections():
    prompt = render_analyst_prompt("news", "us")

    assert "### Pre-fetched US macro regime (FRED)" in prompt
    assert "### Pre-fetched Fed prediction-market scenarios (Kalshi / Polymarket)" in prompt
    assert "### Pre-fetched Fed Funds futures term structure" in prompt
    assert "valid only at its printed `fetched_at`" in prompt
    assert "monthly term structure, not a directly comparable meeting-probability" in prompt


def test_us_fundamentals_prompt_receives_finnhub_auxiliary_blocks_without_earnings_call():
    prompt = render_analyst_prompt("fundamentals", "us")

    assert "### Pre-fetched Finnhub insider transactions and sentiment" in prompt
    assert "### Pre-fetched Finnhub lobbying / government contracts / patents / H-1B / FDA data" in prompt
    assert "Alternative-data coverage is asymmetric by industry" in prompt
    assert "earnings-call" not in prompt.lower()
    assert "transcript" not in prompt.lower()


def test_us_sentiment_prompt_forbids_invented_alpha_vantage_scores():
    prompt = render_analyst_prompt("sentiment", "us")

    assert "Do not invent vendor sentiment scores" in prompt
    assert "no longer supplies Alpha Vantage sentiment/relevance scores" in prompt
    assert "Finnhub company news" in prompt
