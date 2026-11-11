from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
TEST_ROOT = REPO_ROOT / "apps" / "open-trading-api" / "backtester" / "tests"
WATCHBOT_EXECUTION_PATH = TEST_ROOT / "test_intraday_document_watchbot_execution_coverage.py"
SMOKE_MANIFEST_PATH = TEST_ROOT / "test_intraday_document_smoke_manifest_coverage.py"
SMOKE_END_TO_END_PATH = TEST_ROOT / "test_intraday_document_smoke_set_end_to_end.py"


WATCHBOT_EXECUTION_PRESETS = {
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "rsi_ema_pullback_3m",
    "vwap_compression_breakout_15m",
    "orb_supercycle_trail_15m",
    "adaptive_exit_regime_15m",
    "higher_tf_adaptive_exit_regime_15m",
}

SMOKE_PRESETS = {
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m",
}
