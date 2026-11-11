from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEMPLATES_DIR = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental"
TESTS_DIR = REPO_ROOT / "apps/open-trading-api/backtester/tests"

SECTION_132_REQUIRED_TOKENS = {
    "macd_bull_divergence_3m",
    "rsi_bull_divergence_3m",
    "stoch_bull_divergence_3m",
    "test_intraday_branch_family_coverage.py",
    "test_intraday_strategy_surface_coverage.py",
}
SECTION_133_REQUIRED_TOKENS = {
    "bb_volume_psar_supercycle_3m",
    "ma20_stoch_psar_supercycle_15m",
    "test_intraday_branch_family_coverage.py",
    "test_intraday_strategy_surface_coverage.py",
    "test_intraday_validation_matrix_coverage.py",
}
REQUIRED_EXISTING_TEST_FILES = {
    "test_intraday_branch_family_coverage.py",
    "test_intraday_validation_matrix_coverage.py",
}
REQUIRED_TEMPLATE_FILES = {
    "macd_bull_divergence_3m.kis.yaml",
    "rsi_bull_divergence_3m.kis.yaml",
    "stoch_bull_divergence_3m.kis.yaml",
    "bb_volume_psar_supercycle_3m.kis.yaml",
    "ma20_stoch_psar_supercycle_15m.kis.yaml",
}
