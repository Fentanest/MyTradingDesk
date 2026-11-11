from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
OPEN_TRADING_API_ROOT = REPO_ROOT / "apps" / "open-trading-api"

PARSER_PATH = OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "parser.rs"
BUILDER_TYPES_PATH = OPEN_TRADING_API_ROOT / "frontend-shared" / "src" / "strategy" / "builder-types.ts"
WATCHBOT_MODEL_PATH = OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "watch_bot" / "model.rs"
WATCHBOT_EVALUATION_PATH = OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "watch_bot" / "evaluation.rs"
WATCHBOT_FORM_PATH = OPEN_TRADING_API_ROOT / "strategy_builder" / "frontend" / "src" / "components" / "board" / "watch-bot" / "WatchBotJobForm.tsx"

DOCUMENT_SECTION_33_RISK_FIELDS = {
    "stop_loss",
    "take_profit",
    "trailing_stop",
}
DOCUMENT_SECTION_34_WATCHBOT_MODEL_FIELDS = {
    "signal_timeframe",
    "quantity_per_trade",
    "position_limit_basis",
    "position_limit_amount",
    "position_limit_ratio_pct",
    "cooldown_seconds",
    "auto_sell",
}
DOCUMENT_SECTION_34_EVALUATION_ANCHORS = {
    "signal_timeframe",
    "cooldown_seconds",
}
DOCUMENT_SECTION_34_FORM_ANCHORS = {
    "quantityPerTrade",
    "signalTimeframe",
    "positionLimitBasis",
    "cooldownSeconds",
    "autoSell",
}
