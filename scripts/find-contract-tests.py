#!/usr/bin/env python3
"""Print pytest commands for tracked Python tests referencing changed paths."""
import argparse
import re
import shlex
import os
import sys
import subprocess
from pathlib import Path

SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from _mtd_common.utils import git_env as _git_env  # noqa: E402


root = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser(description=__doc__)
inputs = parser.add_mutually_exclusive_group()
inputs.add_argument('base', nargs='?', help='git diff base...HEAD (default: HEAD~1)')
inputs.add_argument('--files', nargs='+', help='explicit repository-relative changed paths')
args = parser.parse_args()
changed = args.files if args.files is not None else subprocess.check_output(
    ['git', 'diff', '--name-only', '-z', (args.base or 'HEAD~1') + '...HEAD'],
    cwd=root, text=True, env=_git_env()).rstrip('\0').split('\0')
changed = [Path(path).as_posix().removeprefix('./') for path in changed if path]
tracked = subprocess.check_output(['git', 'ls-files', '-z', '*.py'], cwd=root, text=True, env=_git_env())
selected = []
for name in sorted(filter(None, tracked.split('\0'))):
    path = Path(name)
    if 'tests' not in path.parts:
        continue
    source = (root / path).read_text(encoding='utf-8')
    if re.search(r'^\s*(?:async )?def test_\w+\(', source, re.M) and any(p in source for p in changed):
        selected.append(name)
print(f'# changed={len(changed)} contract test files={len(selected)}')
for name in selected:
    print('python3 -m pytest -q ' + shlex.quote(name))
if not selected:
    print('# No referencing contract tests found (0); check other direct consumers manually.')
