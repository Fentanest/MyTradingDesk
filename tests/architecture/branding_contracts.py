"""F-4 MyTradingDesk 사용자 노출 브랜딩 계약.

결론: 추적된 실행 소스 전역을 확장자별로 재귀 검사하고, 앱 소유자를 KIS로
표현하던 조합과 독립 웹 런타임 이름의 재등장을 금지한다. 특정 프런트 디렉터리만
검사하는 방식은 새 UI/MCP/리포트 생성기를 놓치므로 기각했다.

KIS 시세·KIS 계좌·KIS Trading MCP와 ``kis_backtest`` Python 패키지는 브로커
기능 또는 호환 식별자다. 광역 wildcard 허용목록으로 숨기지 않고 금지 패턴을
앱 브랜딩 조합으로 좁혔다. 명시적 허용목록은 비어 있으며, 문서·fixture·vendor·
generated/build 산출물은 각 소유 계약에서 검사하므로 이 실행 소스 계약에서 뺀다.
"""

from __future__ import annotations

import re
import os
import subprocess
from pathlib import Path

import pytest

# 저장소 지정 환경 변수는 cwd/-C 를 무시하고 다른 저장소를 읽거나 쓴다 — 판정에 쓰는 git 호출에서 제거한다.
_GIT_REPOSITORY_ENV = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
                       "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX")


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in _GIT_REPOSITORY_ENV}

ROOT = Path(__file__).resolve().parents[2]

EXECUTABLE_SUFFIXES = {
    ".css",
    ".go",
    ".html",
    ".js",
    ".jsx",
    ".json",
    ".py",
    ".rs",
    ".scss",
    ".sh",
    ".toml",
    ".ts",
    ".tsx",
    ".txt",
    ".webmanifest",
    ".yaml",
    ".yml",
}

# 목적/소유자: docs는 기록 정본, fixture/sample은 테스트 원문, generated는
# scripts/check-generated-drift.py, vendor/build는 각 패키지 도구가 소유한다.
EXCLUDED_PREFIXES = (
    "docs/",
    "apps/tradingagents/samples/",
)
EXCLUDED_PARTS = {
    ".next",
    "build",
    "dist",
    "fixtures",
    "generated",
    "node_modules",
    "target",
    "vendor",
}

# 최소 허용목록. 브로커 기능 표기는 애초 금지 패턴에 포함하지 않는다.
ALLOWED_MATCHES: dict[str, str] = {}

LEGACY_APP_BRAND = re.compile(
    r"\bKIS[ _-]+(?:"
    r"Backtest(?:er|ing)?(?:[ _-]+Framework)?|"
    r"Strategy(?:[ _-]+Builder)?|"
    r"Trading[ _-]+Desk|"
    r"Auto[ _-]+Trading(?:[ _-]+(?:Live|Dry-Run))?[ _-]+Bot|"
    r"Watch[ _-]+Bot|Workspace"
    r")\b"
)
LEGACY_RUNTIME_BRAND = re.compile(r"\bTradingAgents[ _-]+Web(?:[ _-]+\(gateway\))?\b")
LEGACY_REPORT_BRAND = re.compile(r"\b" + "kis_backtest" + r"로 생성됨\b")


def _repository_executable_sources() -> list[Path]:
    completed = subprocess.run(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z"],
        cwd=ROOT,
        check=True,
        capture_output=True,
        env=_git_env(),
    )
    sources: list[Path] = []
    for raw_path in completed.stdout.decode("utf-8").split("\0"):
        if not raw_path or raw_path.startswith(EXCLUDED_PREFIXES):
            continue
        relative = Path(raw_path)
        if relative.suffix not in EXECUTABLE_SUFFIXES:
            continue
        if any(part in EXCLUDED_PARTS for part in relative.parts):
            continue
        # git ls-files --cached still includes deletions before staging.
        if not (ROOT / relative).is_file():
            continue
        sources.append(relative)
    assert sources, "no executable source selected"
    return sources
