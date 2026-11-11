from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
PHASE1_GUARD_PATHS = [
    REPO_ROOT
    / "apps"
    / "open-trading-api"
    / "backtester"
    / "tests"
    / "test_intraday_document_primitive_plan_coverage.py",
    REPO_ROOT
    / "apps"
    / "open-trading-api"
    / "backtester"
    / "tests"
    / "test_intraday_document_missing_feature_gap_coverage.py",
]
PHASE2_GUARD_PATHS = [
    REPO_ROOT
    / "apps"
    / "open-trading-api"
    / "backtester"
    / "tests"
    / "test_intraday_document_builder_yaml_coverage.py",
    REPO_ROOT
    / "apps"
    / "open-trading-api"
    / "backtester"
    / "tests"
    / "test_intraday_document_risk_and_watchbot_settings_coverage.py",
]



FOUNDATION_TOKENS = {
    "volume_ratio",
    "opening_range",
    "time_window_guard",
    "rsi_regime",
    "supercycle_regime",
    "macd_divergence",
    "adaptive_exit",
    "stop_loss",
    "take_profit",
    "trailing_stop",
    "signal_timeframe",
    "forceExitAtHhmm",
    "allowEntryAfterHhmm",
}
