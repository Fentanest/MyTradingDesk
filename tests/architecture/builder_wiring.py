from pathlib import Path
import re


from .conftest import normalize_source

from .ui_components_contracts import extract_ts_functions

ROOT = Path(__file__).resolve().parents[2]
FE = ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend" / "src"


def read(relative: str) -> str:
    return (FE / relative).read_text(encoding="utf-8")
