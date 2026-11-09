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


def test_f2_m7_order_gate_call_is_wired() -> None:
    # The shared gate has behavioral coverage; this pins its production caller.
    evaluation = " ".join(_between(
        _read(EVALUATION_PATH), "async fn evaluate_job_once_measured(",
        "async fn load_symbol_fundamentals(",
    ).split())
    assert evaluation.count("protection_order_gate(") == 1
    assert (
        "let order_decision = protection_order_gate(order_decision, &updated, row, daily_buy_limit, &today);"
    ) in evaluation


def test_s8_cap_is_wired_after_volatility_before_daily_gate_and_reductions() -> None:
    # SPL-S8-F1 B3/N2: production wiring, including the formerly surviving M8.
    evaluation = " ".join(_between(
        _read(EVALUATION_PATH), "async fn evaluate_job_once_measured(",
        "async fn load_symbol_fundamentals(",
    ).split())
    # SW-P4-F2 (ef01fd48) caps only when a sizing policy exists; the call stays at the same step.
    # The whole assignment is the anchor, so discarding the capped result fails (SW-INT2-F2 N6).
    cap = (
        "let order_decision = if let Some(sizing) = policy_sizing.as_ref() {"
        " super::effective_policy::cap_order(order_decision, &strategy_runtime, sizing)"
        " } else { order_decision };"
    )
    assert evaluation.count("super::effective_policy::cap_order(") == 1
    assert evaluation.count(cap) == 1
    assert evaluation.index("super::effective_policy::order_config(") < evaluation.index("desired_order_for_signal(")
    assert (
        evaluation.index("volatility_target_quantity(")
        < evaluation.index("quantity: decision.quantity,")
        < evaluation.index(cap)
        < evaluation.index("protection_order_gate(")
        < evaluation.index("research_confidence_quantity(")
        < evaluation.index("regime_quantity(")
    )


def test_f2_m8_stop_cancel_result_reaches_intent_gate() -> None:
    submission = " ".join(_between(
        _read(EVALUATION_PATH), "// Cancel only a candidate", "// Persist the latch/cursor",
    ).split())
    assert submission.count("cancel_broker_stop_any(") == 1
    assert "let cancellation = cancel_broker_stop_any(" in submission
    assert submission.count("stop_cancellation = Some(cancellation);") == 1
    assert submission.count("protected_live_intent(") == 1
    assert (
        "let Some(mut intent) = protected_live_intent(row, stop_cancellation, |row| new_live_order_intent("
    ) in submission
    assert ")) else { continue; }; super::protect_ledger::reserve(&mut intent.fill, money);" in submission


def test_f2_m9_gap_pending_registers_deferred_symbol() -> None:
    cycle = " ".join(_read(CYCLE_PATH).split())
    deferred = _between(cycle, 'if err.starts_with("PROTECT_GAP_PENDING:")',
                        "if super::workspace::is_stale_job_commit_error(&err)")
    assert cycle.count("deferred_symbols.insert(") == 1
    assert (
        "deferred_symbols.insert(record.event.symbol.to_ascii_uppercase(), "
        "tokio::time::Instant::now() + std::time::Duration::from_secs("
        "snapshot.config.interval_seconds.max(MIN_INTERVAL_SECONDS)));"
    ) in deferred
    assert "next_poll = tokio::time::Instant::now(); continue;" in deferred
    assert (
        "deferred_symbols.retain(|_, retry_at| *retry_at > tokio::time::Instant::now()); "
        "let excluded = deferred_symbols.keys().cloned().collect(); "
        "if let Some(record) = super::event_runtime::next_pending_runtime_event_except(&snapshot, &excluded)"
    ) in cycle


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


def test_document_time_window_guard_execution_surface() -> None:
    doc_text = _read(DOC_PATH)
    constants_text = _read(CONSTANTS_PATH)
    indicators_text = _read(INDICATORS_PATH)
    dsl_text = _read(DSL_PATH)
    strategy_text = _read(STRATEGY_PATH)
    model_text = _read(MODEL_PATH)
    evaluation_text = _read(EVALUATION_PATH)
    vwap_template_text = _read(VWAP_TEMPLATE_PATH)
    orb_template_text = _read(ORB_TEMPLATE_PATH)
    higher_tf_template_text = _read(HIGHER_TF_TEMPLATE_PATH)
    watchbot_exec_test_text = _read(WATCHBOT_EXEC_TEST_PATH)
    matrix_text = _read(MATRIX_PATH)

    assert "### B. `time_window_guard`" in doc_text
    assert "Builder catalog에서 `time_window_guard`를 단일 primitive로 노출하고" in doc_text
    assert "watch-bot 모델과 실행 루프도 같은 시간 규칙 필드를 공유하며" in doc_text
    assert "`strategy_builder/frontend/src/lib/builder/constants.ts`" in doc_text
    assert "`backtester/kis_backtest/core/indicator.py`" in doc_text
    assert "`backtester/kis_backtest/codegen/validator.py`" in doc_text
    assert "`backtester/kis_backtest/codegen/generator.py`" in doc_text
    assert "`core-engine-rust/src/indicators.rs`" in doc_text
    assert "`core-engine-rust/src/dsl.rs`" in doc_text
    assert "`core-engine-rust/src/strategy.rs`" in doc_text
    assert "`core-engine-rust/src/watch_bot/model.rs`" in doc_text
    assert "`core-engine-rust/src/watch_bot/evaluation.rs`" in doc_text
    assert "`backtester/templates/vwap_compression_breakout_15m.kis.yaml`" in doc_text
    assert "`backtester/templates/orb_supercycle_trail_15m.kis.yaml`" in doc_text
    assert "`backtester/templates/higher_tf_orb_atr_trail_reclaim_3m.kis.yaml`" in doc_text
    assert "`backtester/validation/intraday_preset_matrix.json`" in doc_text
    assert "`test_intraday_document_watchbot_execution_coverage.py`" in doc_text
    assert "`test_intraday_document_time_window_guard_execution_surface.py`" in doc_text

    assert 'id: "time_window_guard"' in constants_text
    assert 'nameKo: "시간 규칙"' in constants_text

    assert "pub fn time_window_guard_allow_entry(" in indicators_text
    assert "pub fn time_window_guard_force_exit(" in indicators_text
    assert "pub fn time_window_guard_overnight_allowed(" in indicators_text
    assert '"time_window_guard_allow_entry" => indicators::time_window_guard_allow_entry(' in dsl_text
    assert '"time_window_guard_force_exit" => indicators::time_window_guard_force_exit(' in dsl_text
    assert '"time_window_guard_overnight_allowed" => {' in dsl_text
    assert '"time_window_guard" => {' in strategy_text
    assert '"time_window_guard_allow_entry" => Some(("time_window_guard", "value"))' in strategy_text
    assert '"time_window_guard_force_exit" => Some(("time_window_guard", "force_exit"))' in strategy_text

    assert "pub signal_timeframe: String," in model_text
    assert "pub entry_allowed_after_hhmm: Option<String>," in model_text
    assert "pub entry_allowed_before_hhmm: Option<String>," in model_text
    assert "pub force_exit_at_hhmm: Option<String>," in model_text
    assert "pub allow_overnight: Option<bool>," in model_text
    assert "updated.config.signal_timeframe" in evaluation_text
    _assert_watchbot_time_window_guard(evaluation_text)
    entry_window_guard = evaluation_text.index(
        "let selected_market_minutes = session_context.local_minutes()?;"
    )
    base_order_decision = evaluation_text.index(
        "let base_order_decision = desired_order_for_signal("
    )
    buy_block = evaluation_text.index(
        "} if !entry_window_open => OrderDecision::Blocked"
    )
    assert entry_window_guard < base_order_decision < buy_block
    assert "side: Side::Buy," in evaluation_text[base_order_decision:buy_block]

    assert "id: time_window_guard" in vwap_template_text
    assert "alias: session_gate" in vwap_template_text
    assert "id: time_window_guard" in orb_template_text
    assert "alias: session_gate" in orb_template_text
    assert "id: time_window_guard" in higher_tf_template_text
    assert "alias: session_gate" in higher_tf_template_text

    assert '"time_window_and_force_exit"' in watchbot_exec_test_text
    assert '"time_window_guard mirrors watchbot time window"' in watchbot_exec_test_text
    assert '"force_exit_at_hhmm applies when overnight is disabled"' in watchbot_exec_test_text

    assert '"strategy_id": "vwap_compression_breakout_15m"' in matrix_text
    assert '"strategy_id": "orb_supercycle_trail_15m"' in matrix_text
    assert '"time_window_guard mirrors watchbot time window"' in matrix_text
    assert '"force_exit_at_hhmm applies when overnight is disabled"' in matrix_text


def test_watchbot_time_window_guard_contract_rejects_branch_and_time_mutations() -> None:
    evaluation_text = _read(EVALUATION_PATH)
    _assert_watchbot_time_window_guard(evaluation_text)

    sell_guard_mutation = evaluation_text.replace(
        BUY_ENTRY_WINDOW_GUARD,
        BUY_ENTRY_WINDOW_GUARD.replace("side: Side::Buy,", "side: Side::Sell,"),
        1,
    )
    assert sell_guard_mutation != evaluation_text
    with pytest.raises(AssertionError):
        _assert_watchbot_time_window_guard(sell_guard_mutation)

    zero_force_exit_time_mutation = evaluation_text.replace(
        FORCE_EXIT_CALL,
        FORCE_EXIT_CALL.replace("selected_market_minutes >= force", "0 >= force"),
        1,
    )
    assert zero_force_exit_time_mutation != evaluation_text
    with pytest.raises(AssertionError):
        _assert_watchbot_time_window_guard(zero_force_exit_time_mutation)
