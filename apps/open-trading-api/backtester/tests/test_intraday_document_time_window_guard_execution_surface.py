from pathlib import Path

import pytest


REPO_ROOT = Path(__file__).resolve().parents[4]
DOC_PATH = REPO_ROOT / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
CONSTANTS_PATH = REPO_ROOT / "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/constants.ts"
INDICATORS_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/indicators.rs"
DSL_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/dsl.rs"
STRATEGY_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/indicator_map.rs"
MODEL_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/watch_bot/model.rs"
EVALUATION_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/watch_bot/evaluation.rs"
CYCLE_PATH = EVALUATION_PATH.with_name("cycle.rs")
VWAP_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/vwap_compression_breakout_15m.kis.yaml"
ORB_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/orb_supercycle_trail_15m.kis.yaml"
HIGHER_TF_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/higher_tf_orb_atr_trail_reclaim_3m.kis.yaml"
WATCHBOT_EXEC_TEST_PATH = REPO_ROOT / "apps/open-trading-api/backtester/tests/test_intraday_document_watchbot_execution_coverage.py"
MATRIX_PATH = REPO_ROOT / "apps/open-trading-api/backtester/validation/intraday_preset_matrix.json"

FORCE_EXIT_CALL = "policy.force_exit.is_some_and(|force| selected_market_minutes >= force)"
BUY_ENTRY_WINDOW_GUARD = """OrderDecision::Ready {
                            side: Side::Buy,
                            quantity: _,
                            signal_label,
                            note: _,
                        } if !entry_window_open => OrderDecision::Blocked"""


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8")


def _between(text: str, start: str, end: str) -> str:
    start_index = text.index(start)
    end_index = text.index(end, start_index)
    return text[start_index:end_index]










def _assert_watchbot_time_window_guard(evaluation_text: str) -> None:
    protection_pass = evaluation_text.index("for protection_only in [true, false] {")
    history_input = _between(
        evaluation_text,
        ") = if protection_only {",
        "let intraday_signal = !protection_only",
    )
    assert """if protection_only {
                    (
                        Vec::new(),
                        None,
                        Err("protection_only".to_string()),
                        false,
                        None,
                    )
                } else {
                    let _history_stage = enter(Stage::StoreHistory);""" in history_input
    assert protection_pass < evaluation_text.index("let history = super::history::fetch(")
    assert """if !protection_only && protection_attempted.contains(&normalized_code) {
                    continue;
                }""" in evaluation_text

    time_guard_setup = _between(
        evaluation_text,
        "let selected_market_minutes = session_context.local_minutes()?;",
        "let episode_base_qty = row",
    )
    assert "let policy = &strategy_runtime.risk().policy;" in time_guard_setup
    assert time_guard_setup.count("policy.entry_open(selected_market_minutes)") == 1
    assert "let entry_window_open = policy.entry_open(selected_market_minutes);" in time_guard_setup
    assert time_guard_setup.count(FORCE_EXIT_CALL) == 1
    assert "let force_exit_due = !policy.allow_overnight" in time_guard_setup
    assert evaluation_text.count("policy.entry_open(selected_market_minutes)") == 1
    assert evaluation_text.count(FORCE_EXIT_CALL) == 1
    assert """if protection_only && !(force_exit_due || protective_reason.is_some() || row.protect.latched) {
                    continue;
                }
                if protection_only {
                    protection_attempted.insert(normalized_code.clone());
                }""" in evaluation_text

    liquidation_priority = _between(
        evaluation_text, "pub(super) fn protection_order_decision(", "pub(super) fn protection_order_gate("
    )
    order_decision = _between(
        evaluation_text, "let order_decision = protection_order_decision(row,", "// ROAD-RISK-1:"
    )
    assert "force_exit_due, protective_reason, long_horizon_exit" in order_decision
    assert "!entry_window_open" not in liquidation_priority
    assert "side: Side::Sell," in liquidation_priority
    protective_sell = liquidation_priority.split("} else if let Some(reason)", maxsplit=1)[0]
    assert "if (force_exit_due || protective_reason.is_some()) && holding > 0 && fresh" in protective_sell
    assert '"PROTECTIVE_SELL"' in protective_sell
    assert '"FORCE_SELL"' in protective_sell
    assert protective_sell.index('"FORCE_SELL"') < protective_sell.index("} else if row.protect.latched")
    assert "super::protect_ledger::latch_decision(row, fills, fresh)" in protective_sell
    entry_match = order_decision.split("match order_decision {", maxsplit=1)[1]
    assert entry_match.count("if !entry_window_open") == 1
    assert BUY_ENTRY_WINDOW_GUARD in entry_match
    assert entry_match.index("} if stale_us_minute_without_feed") < entry_match.index(
        "} if !entry_window_open"
    ) < entry_match.index("other => other,")
