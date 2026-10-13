from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
WATCHBOT_EXECUTION_PATH = (
    REPO_ROOT
    / "apps"
    / "open-trading-api"
    / "backtester"
    / "tests"
    / "test_intraday_document_watchbot_execution_coverage.py"
)
WATCHBOT_PHASE5_TRACEABILITY_PATH = (
    REPO_ROOT
    / "apps"
    / "open-trading-api"
    / "backtester"
    / "tests"
    / "test_intraday_document_watchbot_phase5_traceability.py"
)


PHASE3_REPRESENTATIVE_PRESETS = {
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "rsi_ema_pullback_3m",
    "vwap_compression_breakout_15m",
    "orb_supercycle_trail_15m",
    "adaptive_exit_regime_15m",
    "higher_tf_adaptive_exit_regime_15m",
}




def test_phase3_watchbot_representatives_stay_linked_across_guard_chain() -> None:
    watchbot_execution_text = WATCHBOT_EXECUTION_PATH.read_text(encoding="utf-8")
    watchbot_phase5_traceability_text = WATCHBOT_PHASE5_TRACEABILITY_PATH.read_text(
        encoding="utf-8"
    )

    for preset in PHASE3_REPRESENTATIVE_PRESETS:
        assert preset in watchbot_execution_text, (
            f"watch-bot execution coverage no longer references {preset}"
        )
        assert preset in watchbot_phase5_traceability_text, (
            f"watch-bot Phase 5 traceability no longer references {preset}"
        )
