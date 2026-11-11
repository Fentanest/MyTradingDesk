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
    "7.1": {
        "preset": "bb_volume_breakout_3m",
        "guard": "test_intraday_document_strategy_section_execution_surface.py",
    },
    "7.2": {
        "preset": "rsi_ema_pullback_3m",
        "guard": "test_intraday_document_mid_strategy_sections_execution_surface.py",
    },
    "7.3": {
        "preset": "opening_range_reclaim_3m",
        "guard": "test_intraday_document_opening_range_strategy_section_execution_surface.py",
    },
    "7.4": {
        "preset": "macd_bull_divergence_3m",
        "guard": "test_intraday_document_macd_strategy_section_execution_surface.py",
    },
    "7.5": {
        "preset": "vwap_compression_breakout_15m",
        "guard": "test_intraday_document_mid_strategy_sections_execution_surface.py",
    },
    "7.6": {
        "preset": "ma20_stoch_pullback_15m",
        "guard": "test_intraday_document_remaining_strategy_sections_execution_surface.py",
    },
    "7.7": {
        "preset": "orb_supercycle_trail_15m",
        "guard": "test_intraday_document_remaining_strategy_sections_execution_surface.py",
    },
}
