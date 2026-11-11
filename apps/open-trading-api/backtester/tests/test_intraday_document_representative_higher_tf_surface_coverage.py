from __future__ import annotations

import json
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEMPLATES_DIR = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental"
MATRIX_PATH = (
    REPO_ROOT
    / "apps/open-trading-api/backtester/validation/intraday_preset_matrix.json"
)

DOCUMENT_REPRESENTATIVE_HIGHER_TF_SURFACE_PRESETS = {
    "higher_tf_bb_volume_breakout_3m",
    "higher_tf_rsi_ema_pullback_3m",
    "higher_tf_orb_reclaim_3m",
    "higher_tf_macd_bull_divergence_3m",
    "higher_tf_vwap_compression_breakout_15m",
    "higher_tf_ma20_stoch_pullback_15m",
    "higher_tf_orb_supercycle_trail_15m",
}
