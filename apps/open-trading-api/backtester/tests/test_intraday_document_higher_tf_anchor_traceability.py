from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TESTS_DIR = REPO_ROOT / "apps/open-trading-api/backtester/tests"
BRANCH_COVERAGE_PATH = TESTS_DIR / "test_intraday_document_representative_higher_tf_branch_coverage.py"
SURFACE_COVERAGE_PATH = TESTS_DIR / "test_intraday_document_representative_higher_tf_surface_coverage.py"

EXPECTED_PROOF_ANCHORS = {
    "test_intraday_higher_tf_baseline_family_coverage.py",
    "test_intraday_document_representative_higher_tf_branch_coverage.py",
    "test_intraday_document_representative_higher_tf_surface_coverage.py",
}

EXPECTED_HIGHER_TF_REPRESENTATIVES = {
    "higher_tf_bb_volume_breakout_3m",
    "higher_tf_rsi_ema_pullback_3m",
    "higher_tf_orb_reclaim_3m",
    "higher_tf_macd_bull_divergence_3m",
    "higher_tf_vwap_compression_breakout_15m",
    "higher_tf_ma20_stoch_pullback_15m",
    "higher_tf_orb_supercycle_trail_15m",
}
