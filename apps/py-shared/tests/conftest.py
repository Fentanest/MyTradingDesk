"""Make ``pytest`` find ``mtd_shared`` without ``PYTHONPATH`` in this package."""

from __future__ import annotations

import importlib.util
import sys
from pathlib import Path

if importlib.util.find_spec("mtd_shared") is None:
    _py_shared = Path(__file__).resolve().parents[1]
    if (_py_shared / "mtd_shared").is_dir():
        sys.path.insert(0, str(_py_shared))
