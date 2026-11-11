from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
RECOMMENDED_TRACEABILITY_GUARD = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/tests/test_intraday_document_recommended_bundle_traceability.py"
)
ROOT_TO_HIGHER_TF_GUARD = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/tests/test_intraday_document_representative_root_to_higher_tf_mapping.py"
)
HIGHER_TF_TRACEABILITY_GUARD = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/tests/test_intraday_document_higher_tf_anchor_traceability.py"
)

RECOMMENDED_ROOT_TO_HIGHER_TF = {
    "bb_volume_breakout_3m": "higher_tf_bb_volume_breakout_3m",
    "opening_range_reclaim_3m": "higher_tf_orb_reclaim_3m",
    "ma20_stoch_pullback_15m": "higher_tf_ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m": "higher_tf_orb_supercycle_trail_15m",
}
