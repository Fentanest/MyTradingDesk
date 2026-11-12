#!/usr/bin/env python3
"""Print pytest commands for tracked Python tests referencing changed paths."""
import argparse
import re
import shlex
import os
import subprocess
from pathlib import Path

# 저장소 지정 환경 변수는 cwd/-C 를 무시하고 다른 저장소를 읽거나 쓴다 — 판정에 쓰는 git 호출에서 제거한다.
_GIT_REPOSITORY_ENV = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
                       "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX")


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in _GIT_REPOSITORY_ENV}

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
