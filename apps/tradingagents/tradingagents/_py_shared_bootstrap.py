"""Put the sibling ``apps/py-shared`` package on ``sys.path`` for bare source runs.

Installed environments (Docker/venv) declare ``mytradingdesk-py-shared`` as a
dependency and never enter this fallback. If the in-repo package is missing we
fail closed with the original ``mtd_shared`` import error instead of guessing.
"""

from __future__ import annotations

import sys
from pathlib import Path


def ensure_py_shared_on_path() -> Path:
    py_shared = Path(__file__).resolve().parents[2] / "py-shared"
    if not (py_shared / "mtd_shared").is_dir():
        raise ModuleNotFoundError(
            "mtd_shared is not installed and apps/py-shared is missing",
            name="mtd_shared",
        )
    value = str(py_shared)
    if value not in sys.path:
        sys.path.insert(0, value)
    return py_shared
