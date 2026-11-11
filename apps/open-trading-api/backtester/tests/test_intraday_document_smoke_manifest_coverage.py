from __future__ import annotations

import json
from pathlib import Path


MATRIX_PATH = Path(__file__).resolve().parents[1] / "validation" / "intraday_preset_matrix.json"


DOCUMENT_REQUIRED_SMOKE_MANIFEST_CHECKS = {
    "backtest_smoke_cases": {
        "bb_volume_breakout_3m": {
            "interval accepted",
            "volume_ratio resolves",
            "bollinger and ema dependencies resolve",
            "backtest result payload generated",
        },
        "opening_range_reclaim_3m": {
            "opening_range resolves",
            "volume_ratio resolves",
            "entry and exit graph compile",
            "backtest result payload generated",
        },
        "ma20_stoch_pullback_15m": {
            "ema dependencies resolve",
            "stochastic outputs compile",
            "watch_bot time metadata is present",
            "backtest result payload generated",
        },
        "orb_supercycle_trail_15m": {
            "opening_range resolves",
            "supercycle_regime resolves",
            "adaptive_exit resolves",
            "time_window_guard resolves",
            "backtest result payload generated",
        },
    },
    "watchbot_invariant_cases": {
        "bb_volume_breakout_3m": {
            "completed bar only evaluation",
            "no duplicate same-bar order",
            "watchbot default time window is visible in selector and form",
            "same-day exit rules remain consistent with preset metadata",
            "bollinger and volume breakout logic compiles in watch-bot runtime",
        },
        "opening_range_reclaim_3m": {
            "completed bar only evaluation",
            "no duplicate same-bar order",
            "time_window_guard mirrors watchbot time window",
            "early-session entry window is applied",
            "opening range snapshot is persisted before reclaim entries",
        },
        "ma20_stoch_pullback_15m": {
            "completed bar only evaluation",
            "no duplicate same-bar order",
            "stochastic crossover signal evaluates on completed 15m candles",
            "time_window_guard mirrors watchbot time window",
            "allow_overnight false requires force_exit_at_hhmm",
        },
        "orb_supercycle_trail_15m": {
            "supercycle state is persisted",
            "opening range snapshot is persisted",
            "time_window_guard mirrors watchbot time window",
            "watchbot default time window is visible in selector and form",
            "force_exit_at_hhmm applies when overnight is disabled",
        },
    },
}
