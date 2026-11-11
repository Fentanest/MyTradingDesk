from pathlib import Path
import json


BACKTESTER_ROOT = Path(__file__).resolve().parents[1]
OPEN_TRADING_API_ROOT = BACKTESTER_ROOT.parent
STRATEGY_ROOT = OPEN_TRADING_API_ROOT / "frontend-shared" / "src" / "strategy"

DOC_CORE_PRESET_IDS = {
    "bb_volume_breakout_3m",
    "rsi_ema_pullback_3m",
    "opening_range_reclaim_3m",
    "macd_bull_divergence_3m",
    "vwap_compression_breakout_15m",
    "ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m",
}

DOC_CORE_INDICATOR_IDS = {
    "volume_ratio",
    "volume_sma",
    "opening_range",
    "macd_divergence",
    "rsi_regime",
    "supercycle_regime",
    "ema_distance_pct",
    "range_compression",
}


def _read_text(path: Path) -> str:
    return path.read_text(encoding="utf-8")
