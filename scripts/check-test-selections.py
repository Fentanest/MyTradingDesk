#!/usr/bin/env python3
"""Validate the fixed N13 selection names without running any tests."""
import subprocess
import sys
from pathlib import Path

for script in ('test-n13-stage3.py', 'test-n13-u7.py'):
    subprocess.run([sys.executable, str(Path(__file__).with_name(script)),
                    '--check-selection'], check=True)
