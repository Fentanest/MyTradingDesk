from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
ENGINE_SRC = REPO_ROOT / "apps" / "open-trading-api" / "core-engine-rust" / "src"
INDICATOR_SUITE_FILES = (
    ENGINE_SRC / "indicators.rs",
    ENGINE_SRC / "indicator_tests.rs",
)


DOCUMENT_INDICATOR_TEST_ANCHORS = {
    "volume_ratio": "fn volume_ratio_compares_current_bar_to_shifted_average()",
    "opening_range": "fn opening_range_freezes_per_session_and_resets_next_day()",
    "rsi_regime": "fn rsi_regime_detects_bull_and_bear_contexts()",
    "range_compression": "fn range_compression_reports_recent_box_vs_baseline_box_ratio()",
    "macd_divergence": "fn macd_divergence_detects_bull_and_bear_reversal_shapes()",
}
