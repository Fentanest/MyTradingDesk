"""R57 복원 시험: 마운트·내부 경로 경계를 실제 동작으로 단언한다.

행 3: tradingagents 엔트리포인트는 /app/data 루트를 재귀 chown 하지 않고 쓰기 자식
디렉터리 4개만 재귀 chown 한다(읽기 전용 toss-exports 마운트는 건드리지 않는다).
"""

from __future__ import annotations

import os
import stat
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
ENTRYPOINT = ROOT / "apps/tradingagents/docker-entrypoint.sh"


def _run_entrypoint(tmp_path: Path) -> list[list[str]]:
    data_root = tmp_path / "data"
    (data_root / "toss-exports").mkdir(parents=True)
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    log = tmp_path / "calls.log"
    for name in ("chown", "gosu"):
        stub = bin_dir / name
        stub.write_text(
            f'#!/bin/sh\nprintf "%s\\n" "{name} $*" >> "{log}"\n', encoding="utf-8"
        )
        stub.chmod(stub.stat().st_mode | stat.S_IXUSR)
    env = {
        "PATH": f"{bin_dir}:{os.environ['PATH']}",
        "TRADINGAGENTS_DATA_ROOT": str(data_root),
        "TRADINGAGENTS_UID": "4242",
        "TRADINGAGENTS_GID": "4343",
    }
    subprocess.run(
        ["bash", str(ENTRYPOINT), "app-cmd", "--flag"], env=env, check=True
    )
    return [line.split(" ") for line in log.read_text(encoding="utf-8").splitlines()]


def test_tradingagents_entrypoint_chowns_only_writable_children_not_toss_exports(tmp_path):
    calls = _run_entrypoint(tmp_path)
    data_root = str(tmp_path / "data")
    chowns = [c for c in calls if c[0] == "chown"]
    owner = "4242:4343"

    # 루트는 재귀 없이 소유자만, 재귀는 쓰기 자식 4개만.
    assert ["chown", owner, data_root] in chowns
    recursive = [c for c in chowns if c[1] == "-R"]
    assert len(recursive) == 1
    assert recursive[0][2] == owner
    assert sorted(recursive[0][3:]) == sorted(
        f"{data_root}/{child}" for child in ("reports", "cache", "memory", "state")
    )
    # 어떤 chown 도 toss-exports 나 루트 재귀를 대상으로 하지 않는다.
    for call in chowns:
        assert not any(arg.endswith("toss-exports") for arg in call)
    assert not any(c[1] == "-R" and data_root in c[3:] for c in chowns)
    # 권한 낮춘 뒤 원래 명령 실행.
    assert ["gosu", owner, "app-cmd", "--flag"] in calls


# 행 11: 남은 소스 계약 시험 다수가 의존하는 정규화 도구의 값 동작(원문 85191759^ ui_components_contracts.py).
from .conftest import normalize_source  # noqa: E402


def test_source_normalization_preserves_literal_values_and_token_boundaries():
    assert normalize_source('limit = 3_000; call("label with space", limit)') == normalize_source(
        'limit=3000;\ncall( "label with space" , limit )'
    )
    assert normalize_source('"label with space"') != normalize_source('"labelwithspace"')
    assert normalize_source("first second") != normalize_source("firstsecond")
    assert normalize_source("page < limit") != normalize_source("page <= limit")
    assert normalize_source("'x'") != normalize_source('"x"')
    assert normalize_source("mode = 0640") != normalize_source("mode = 640")
    assert normalize_source("call()") not in normalize_source("/* call() */ other()")
    assert normalize_source("return value", language="python") != normalize_source("return\nvalue", language="python")
    assert normalize_source("if ready:\n    send()\n    done()", language="python") != normalize_source(
        "if ready:\n    send()\ndone()", language="python"
    )
    assert normalize_source("if ready:\n    send()", language="python") == normalize_source(
        "if ready: # comment\n  send( )", language="python"
    )
