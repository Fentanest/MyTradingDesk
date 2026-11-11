from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TESTS_DIR = Path(__file__).resolve().parent

SECTION_54_DOCUMENT_ANCHORS = {
    "test_intraday_document_smoke_set_end_to_end.py",
    "test_intraday_timeframe_consistency.py",
    "test_intraday_template_metadata_coverage.py",
}
SECTION_54_SOURCE_EXPECTATIONS = {
    "test_intraday_timeframe_consistency.py": {
        "unsupported experimental signal timeframes",
        "matrix timeframes",
    },
    "test_intraday_template_metadata_coverage.py": {
        "watch_bot.time_window is required",
        "watch_bot.execution_costs is required",
    },
}
SECTION_6_DOCUMENT_ANCHORS = {
    "test_intraday_document_primitive_plan_coverage.py",
    "test_intraday_document_missing_feature_gap_coverage.py",
}
SECTION_6_SOURCE_EXPECTATIONS = {
    "test_intraday_document_primitive_plan_coverage.py": {
        "volume_ratio",
        "opening_range",
        "adaptive_exit",
        "supercycle_regime",
    },
    "test_intraday_document_missing_feature_gap_coverage.py": {
        "4.2_opening_range_and_time_window",
        "4.4_exit_override_and_regime_switch",
        "4.5_mtf_filter",
    },
}
