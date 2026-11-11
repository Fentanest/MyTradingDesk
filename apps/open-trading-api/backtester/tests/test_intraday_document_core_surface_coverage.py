from pathlib import Path
import json


REPO_ROOT = Path(__file__).resolve().parents[4]
BACKTESTER_ROOT = REPO_ROOT / "apps" / "open-trading-api" / "backtester"
TEMPLATES_DIR = BACKTESTER_ROOT / "templates_experimental"
MATRIX_PATH = BACKTESTER_ROOT / "validation" / "intraday_preset_matrix.json"


DOC_CORE_PRESET_IDS = {
    "bb_volume_breakout_3m",
    "rsi_ema_pullback_3m",
    "opening_range_reclaim_3m",
    "macd_bull_divergence_3m",
    "vwap_compression_breakout_15m",
    "ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m",
}
