from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEMPLATES_DIR = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental"
ROOT_BRANCH_GUARD = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/tests/test_intraday_document_representative_branch_coverage.py"
)
HIGHER_TF_BRANCH_GUARD = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/tests/test_intraday_document_representative_higher_tf_branch_coverage.py"
)
HIGHER_TF_SURFACE_GUARD = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/tests/test_intraday_document_representative_higher_tf_surface_coverage.py"
)

REPRESENTATIVE_ROOT_TO_HIGHER_TF = {
    "bb_volume_breakout_3m": "higher_tf_bb_volume_breakout_3m",
    "rsi_ema_pullback_3m": "higher_tf_rsi_ema_pullback_3m",
    "opening_range_reclaim_3m": "higher_tf_orb_reclaim_3m",
    "macd_bull_divergence_3m": "higher_tf_macd_bull_divergence_3m",
    "vwap_compression_breakout_15m": "higher_tf_vwap_compression_breakout_15m",
    "ma20_stoch_pullback_15m": "higher_tf_ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m": "higher_tf_orb_supercycle_trail_15m",
}
