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

DOCUMENT_SECTION_51_PRIMITIVE_IDS = {
    "volume_ratio",
    "opening_range",
    "time_window_guard",
    "rsi_regime",
    "supercycle_regime",
    "macd_divergence",
    "adaptive_exit",
}


def _read_all(paths: list[Path]) -> str:
    return "\n".join(path.read_text(encoding="utf-8") for path in paths)
