from __future__ import annotations

from pathlib import Path

import yaml

from .conftest import normalize_source
import ast

ROOT = Path(__file__).resolve().parents[2]
