from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEMPLATES_DIR = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental"

DOCUMENT_REPRESENTATIVE_HIGHER_TF_BRANCH_REQUIREMENTS = {
    "higher_tf_bb_volume_breakout_3m": {
        "higher_tf_bb_volume_supercycle_trail_3m",
        "higher_tf_bb_volume_psar_supercycle_3m",
        "higher_tf_bb_volume_ema_trail_3m",
        "higher_tf_bb_volume_atr_trail_3m",
        "higher_tf_bb_volume_adaptive_exit_3m",
    },
    "higher_tf_rsi_ema_pullback_3m": {
        "higher_tf_rsi_ema_supercycle_trail_3m",
        "higher_tf_rsi_ema_psar_supercycle_3m",
        "higher_tf_rsi_ema_atr_trail_3m",
        "higher_tf_rsi_ema_adaptive_exit_3m",
    },
    "higher_tf_orb_reclaim_3m": {
        "higher_tf_orb_supercycle_reclaim_3m",
        "higher_tf_orb_psar_supercycle_reclaim_3m",
        "higher_tf_orb_ema_trail_reclaim_3m",
        "higher_tf_orb_atr_trail_reclaim_3m",
        "higher_tf_orb_adaptive_reclaim_3m",
    },
    "higher_tf_macd_bull_divergence_3m": {
        "higher_tf_macd_bull_divergence_supercycle_trail_3m",
        "higher_tf_macd_bull_divergence_psar_supercycle_3m",
        "higher_tf_macd_bull_divergence_ema_trail_3m",
        "higher_tf_macd_bull_divergence_atr_trail_3m",
        "higher_tf_macd_bull_divergence_adaptive_exit_3m",
    },
    "higher_tf_vwap_compression_breakout_15m": {
        "higher_tf_vwap_supercycle_trail_15m",
        "higher_tf_vwap_psar_supercycle_15m",
        "higher_tf_vwap_ema_trail_15m",
        "higher_tf_vwap_atr_trail_15m",
        "higher_tf_vwap_adaptive_exit_regime_15m",
    },
    "higher_tf_ma20_stoch_pullback_15m": {
        "higher_tf_ma20_stoch_supercycle_trail_15m",
        "higher_tf_ma20_stoch_psar_supercycle_15m",
        "higher_tf_ma20_stoch_ema_trail_15m",
        "higher_tf_ma20_stoch_atr_trail_15m",
        "higher_tf_ma20_stoch_adaptive_exit_15m",
    },
    "higher_tf_orb_supercycle_trail_15m": {
        "higher_tf_orb_psar_supercycle_15m",
        "higher_tf_orb_ema_trail_15m",
        "higher_tf_orb_ema_supercycle_trail_15m",
        "higher_tf_orb_ema_atr_trail_15m",
        "higher_tf_orb_adaptive_exit_regime_15m",
    },
}
