from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
OPEN_TRADING_API_ROOT = REPO_ROOT / "apps" / "open-trading-api"

CATALOG_PATHS = [
    OPEN_TRADING_API_ROOT / "frontend-shared" / "src" / "strategy" / "constants.ts",
]
RUNTIME_AND_CODEGEN_PATHS = [
    OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "strategy.rs",
    OPEN_TRADING_API_ROOT / "core-engine-rust" / "src" / "indicator_map.rs",
]

DOCUMENT_SECTION_4_IMPLEMENTED_FEATURE_GROUPS = {
    "4.1_volume_relative": {"volume_ratio"},
    "4.2_opening_range_and_time_window": {"opening_range", "time_window_guard"},
    "4.3_divergence": {"macd_divergence"},
    "4.4_exit_override_and_regime_switch": {"adaptive_exit", "supercycle_regime"},
    "4.5_mtf_filter": {"higher_tf_rsi_regime"},
}


def _read_all(paths: list[Path]) -> str:
    return "\n".join(path.read_text(encoding="utf-8") for path in paths)
