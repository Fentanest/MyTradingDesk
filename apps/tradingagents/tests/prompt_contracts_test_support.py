from __future__ import annotations

from pathlib import Path


APP_ROOT = Path(__file__).resolve().parents[1]


def read_source(*parts: str) -> str:
    return (APP_ROOT.joinpath(*parts)).read_text(encoding="utf-8")

