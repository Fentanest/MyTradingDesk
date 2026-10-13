from __future__ import annotations

from intraday_validation_test_support import (
    intraday_matrix_strategy_ids,
    load_intraday_template_doc,
    load_intraday_validation_matrix,
    template_path_for_strategy,
)


def _enabled_risk_rules(doc: dict) -> list[str]:
    risk = doc.get("risk") or {}
    enabled: list[str] = []
    for name, block in risk.items():
        if isinstance(block, dict) and block.get("enabled"):
            enabled.append(name)
    return enabled




def test_intraday_validation_matrix_templates_validate_and_match_timeframes() -> None:
    matrix = load_intraday_validation_matrix()
    cases = [
        *matrix.get("backtest_smoke_cases", []),
        *matrix.get("watchbot_invariant_cases", []),
    ]

    for case in cases:
        strategy_id = case["strategy_id"]
        assert template_path_for_strategy(strategy_id).exists()

        doc = load_intraday_template_doc(strategy_id)
        watch_bot = doc.get("watch_bot") or {}

        template_timeframe = watch_bot.get("signal_timeframe")
        assert template_timeframe in {"3m", "15m"}
        if case.get("signal_timeframe"):
            assert template_timeframe == case["signal_timeframe"]


def test_intraday_watchbot_matrix_templates_expose_operational_metadata() -> None:
    matrix = load_intraday_validation_matrix()

    for case in matrix.get("watchbot_invariant_cases", []):
        strategy_id = case["strategy_id"]
        doc = load_intraday_template_doc(strategy_id)
        watch_bot = doc.get("watch_bot") or {}
        time_window = watch_bot.get("time_window") or {}

        assert watch_bot.get("signal_timeframe")
        assert str(watch_bot.get("note") or "").strip()
        assert (
            time_window.get("allow_entry_after_hhmm")
            or time_window.get("allow_entry_before_hhmm")
            or time_window.get("force_exit_at_hhmm")
            or "allow_overnight" in time_window
        )

        if time_window.get("allow_overnight") is False:
            assert time_window.get("force_exit_at_hhmm")


def test_intraday_backtest_matrix_templates_expose_risk_defaults() -> None:
    matrix = load_intraday_validation_matrix()

    for case in matrix.get("backtest_smoke_cases", []):
        strategy_id = case["strategy_id"]
        doc = load_intraday_template_doc(strategy_id)

        assert _enabled_risk_rules(doc)
