from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
RECOMMENDED_BUNDLE_COVERAGE_PATH = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/tests/test_intraday_document_recommended_bundle_coverage.py"
)
REPRESENTATIVE_BRANCH_COVERAGE_PATH = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/tests/test_intraday_document_representative_branch_coverage.py"
)

EXPECTED_PROOF_ANCHORS = {
    "test_intraday_document_recommended_bundle_coverage.py",
    "test_intraday_document_representative_branch_coverage.py",
}

EXPECTED_RECOMMENDED_PRESETS = {
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m",
}
