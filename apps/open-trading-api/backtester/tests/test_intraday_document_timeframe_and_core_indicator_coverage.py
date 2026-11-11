from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
OPEN_TRADING_API_ROOT = REPO_ROOT / "apps" / "open-trading-api"

TIMEFRAME_PATHS = [
    OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "main.rs",
    # SPLIT-P4B: the removed Rust backtester is no longer a source anchor.
    OPEN_TRADING_API_ROOT / "strategy_builder" / "frontend" / "src" / "lib" / "markets" / "strategy-timeframes.ts",
]
CORE_INDICATOR_PATHS = [
    OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "strategy.rs",
    OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "indicators.rs",
    OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "dsl.rs",
    OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "indicator_map.rs",
]

DOCUMENT_SECTION_31_TIMEFRAMES = {
    "3m",
    "5m",
    "10m",
    "15m",
    "30m",
    "120m",
    "240m",
    "1d",
    "1w",
    "1mo",
    "1y",
}
DOCUMENT_SECTION_32_INDICATORS = {
    "bollinger",
    "rsi",
    "ema",
    "sma",
    "macd",
    "stochastic",
    "atr",
    "vwap",
    "highest_high",
    "lowest_low",
    "high_pullback_level",
    "low_rebound_level",
    "recent_extrema_band",
}


def _read_all(paths: list[Path]) -> str:
    return "\n".join(path.read_text(encoding="utf-8") for path in paths)
