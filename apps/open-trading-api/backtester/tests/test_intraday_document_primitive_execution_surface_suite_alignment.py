from pathlib import Path
import re


REPO_ROOT = Path(__file__).resolve().parents[4]
DOC_PATH = (
    REPO_ROOT
    / "docs"
    / "implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEST_ROOT = REPO_ROOT / "apps" / "open-trading-api" / "backtester" / "tests"

SECTION_GUARD_MAP = {
    "6.1": {
        "tokens": ["volume_spike"],
        "guards": [
            "test_intraday_document_volume_spike_helper_alignment.py",
            "test_intraday_document_volume_spike_execution_surface.py",
        ],
    },
    "6.2": {
        "tokens": ["opening_range", "time_window_guard"],
        "guards": [
            "test_intraday_document_opening_range_execution_surface.py",
            "test_intraday_document_time_window_guard_execution_surface.py",
        ],
    },
    "6.3": {
        "tokens": ["macd_divergence", "rsi_divergence", "stochastic_divergence"],
        "guards": [
            "test_intraday_document_macd_divergence_execution_surface.py",
            "test_intraday_document_secondary_divergence_execution_surface.py",
        ],
    },
    "6.4": {
        "tokens": ["rsi_regime", "supercycle_regime"],
        "guards": [
            "test_intraday_document_regime_execution_surface.py",
        ],
    },
    "6.5": {
        "tokens": ["adaptive_exit"],
        "guards": [
            "test_intraday_document_adaptive_exit_execution_surface.py",
        ],
    },
}
