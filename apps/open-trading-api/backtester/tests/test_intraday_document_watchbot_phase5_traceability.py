from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
TEST_ROOT = REPO_ROOT / "apps" / "open-trading-api" / "backtester" / "tests"
WATCHBOT_EXECUTION_PATH = TEST_ROOT / "test_intraday_document_watchbot_execution_coverage.py"
PHASE5_TRACEABILITY_PATH = TEST_ROOT / "test_intraday_document_phase5_evidence_traceability.py"


WATCHBOT_EXECUTION_PRESETS = {
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "rsi_ema_pullback_3m",
    "vwap_compression_breakout_15m",
    "orb_supercycle_trail_15m",
    "adaptive_exit_regime_15m",
    "higher_tf_adaptive_exit_regime_15m",
}




def test_watchbot_execution_representatives_stay_linked_to_phase5_traceability() -> None:
    watchbot_execution_text = WATCHBOT_EXECUTION_PATH.read_text(encoding="utf-8")
    phase5_traceability_text = PHASE5_TRACEABILITY_PATH.read_text(encoding="utf-8")

    for preset in WATCHBOT_EXECUTION_PRESETS:
        assert preset in watchbot_execution_text, (
            f"watch-bot execution coverage no longer references {preset}"
        )
        assert preset in phase5_traceability_text, (
            f"Phase 5 traceability no longer references {preset}"
        )
