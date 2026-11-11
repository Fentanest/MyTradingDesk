"""Frozen strategy contract artifacts must exist and match the manifest bytes."""

import hashlib
import json
import re
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
CONTRACT = ROOT / "contracts/strategy"
