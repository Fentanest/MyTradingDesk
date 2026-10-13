from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
OPEN_TRADING_API_ROOT = REPO_ROOT / "apps" / "open-trading-api"

PARSER_PATH = OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "parser.rs"
BUILDER_TYPES_PATH = OPEN_TRADING_API_ROOT / "strategy_builder" / "frontend" / "src" / "types" / "builder.ts"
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


def test_document_section_33_risk_fields_exist_in_parser_and_builder_types() -> None:
    parser_text = PARSER_PATH.read_text(encoding="utf-8")
    builder_types_text = BUILDER_TYPES_PATH.read_text(encoding="utf-8")
    failures: list[str] = []

    for field_name in sorted(DOCUMENT_SECTION_33_RISK_FIELDS):
        if field_name not in parser_text:
            failures.append(f"parser.rs missing risk field {field_name}")
        if field_name not in builder_types_text:
            failures.append(f"builder.ts missing risk field {field_name}")

    assert not failures, "\n".join(failures)


def test_document_section_34_watchbot_settings_exist_across_model_runtime_and_form() -> None:
    model_text = WATCHBOT_MODEL_PATH.read_text(encoding="utf-8")
    evaluation_text = WATCHBOT_EVALUATION_PATH.read_text(encoding="utf-8")
    form_text = WATCHBOT_FORM_PATH.read_text(encoding="utf-8")
    failures: list[str] = []

    for field_name in sorted(DOCUMENT_SECTION_34_WATCHBOT_MODEL_FIELDS):
        if field_name not in model_text:
            failures.append(f"watch_bot/model.rs missing execution setting {field_name}")

    for field_name in sorted(DOCUMENT_SECTION_34_EVALUATION_ANCHORS):
        if field_name not in evaluation_text:
            failures.append(f"watch_bot/evaluation.rs missing runtime anchor {field_name}")

    for field_name in sorted(DOCUMENT_SECTION_34_FORM_ANCHORS):
        if field_name not in form_text:
            failures.append(f"WatchBotJobForm.tsx missing UI anchor {field_name}")

    assert not failures, "\n".join(failures)
