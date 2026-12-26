"""공개 패키지(.gitattributes export-ignore) 점검: 제외 대상은 빠지고 제품 필수 파일은 남는다."""
from __future__ import annotations

import os
import re
import subprocess
import tarfile
from pathlib import Path

from architecture._public_package_helpers import (
    assert_check_public_push_blocks_host_home_paths_and_allows_safe_patterns,
    assert_docs_jobs_archive_not_tracked_and_codex_config_valid_toml,
    assert_package_script_builds_mirror,
    assert_package_script_ignores_inherited_repository_variables,
    public_archive,
)

ROOT = Path(__file__).resolve().parents[1]
MUST_EXCLUDE = (
    "AGENTS.md", "CLAUDE.md", "GEMINI.md", "PROJECT_RULES.md", "CHANGELOG.md",
    ".agents/skills/mtd-scoped-verification/SKILL.md", ".codex/config.toml",
    "docs/agent-dispatch-runbook.md", "docs/deployment-runbook.md", "apps/open-trading-api/CLAUDE.md", "docs/agent-ops-guide.md", "docs/review-notes.md",
    "scripts/agent_ops.py", "tests/agent_ops/test_agent_ops.py",
)
MUST_KEEP = (
    "README.md", "NOTICE", "LICENSES/Apache-2.0.txt", "docker-compose.yml", ".env.example",
    "scripts/deploy-compose.sh", "scripts/init-dev-env.sh", "scripts/package-public.sh", "docs/public-deploy.md",
    "docs/project-contracts.md", "apps/tradingagents/LICENSE",
)


_ARCHIVE: set[str] | None = None


def _public_files() -> set[str]:
    """실제 `git archive HEAD` 산출물의 파일 경로 집합(추적 파일 차집합이 아님)."""
    global _ARCHIVE
    if _ARCHIVE is None:
        _ARCHIVE = public_archive(ROOT)[0]
    return _ARCHIVE


def test_excluded_paths_absent_and_product_files_kept():
    public = _public_files()
    assert not [p for p in MUST_EXCLUDE if p in public]
    assert not [p for p in public if p.startswith(("docs/jobs/", ".sol-logs/", ".claude/", "docs/agent-"))]
    assert [p for p in MUST_KEEP if p not in public] == []


def test_archive_has_no_nested_instructions_runbook_or_sol_logs():
    public = _public_files()
    assert not [p for p in public if re.search(r"(^|/)(CLAUDE|AGENTS|GEMINI|PROJECT_RULES)\.md$", p)]
    assert not [p for p in public if "deployment-runbook" in p or ".sol-logs" in p]
    for p in sorted(public):
        if p.endswith((".md", ".sh", ".py", ".yml")) and p.startswith(("README", "docs/", "scripts/package")):
            text = (ROOT / p).read_text(encoding="utf-8", errors="ignore")
            assert ".sol-logs/PUBLIC" not in text


def test_public_text_has_no_personal_traces_in_readme_and_links_resolve():
    public = _public_files()
    readme = (ROOT / "README.md").read_text(encoding="utf-8")
    assert not re.search(r"10\.20\.10\.\d+|/home/[a-z]", readme)
    broken = []
    for doc in ("README.md", "docs/public-deploy.md", "docs/open-trading-api/system-status-operator-runbook.md",
                "docs/open-trading-api/runtime-architecture-and-storage.md", "PROJECT_STRUCTURE_AND_SERVICES.md"):
        base = Path(doc).parent
        for target in re.findall(r"\]\(([^)#\s]+)(?:#[^)]*)?\)", (ROOT / doc).read_text(encoding="utf-8")):
            if "://" in target or target.startswith("mailto:"):
                continue
            norm = os.path.normpath(str(base / target))
            if not any(p == norm or p.startswith(norm.rstrip("/") + "/") for p in public):
                broken.append(f"{doc}: {target}")
    assert broken == []


def test_package_script_builds_mirror_with_git_head_and_exclusions():
    assert_package_script_builds_mirror(ROOT, _public_files())


def test_package_script_ignores_inherited_repository_variables():
    """호출 환경의 GIT_DIR 등이 다른 저장소를 가리켜도 미러는 새 폴더에만 생기고 그 저장소는 바뀌지 않는다."""
    assert_package_script_ignores_inherited_repository_variables(ROOT, _public_files())


def test_docs_jobs_archive_not_tracked_and_codex_config_valid_toml():
    assert_docs_jobs_archive_not_tracked_and_codex_config_valid_toml(ROOT)


def test_check_public_push_blocks_host_home_paths_and_allows_safe_patterns():
    """scripts/check-public-push.sh 가 호스트 홈 경로 추가를 차단하고 컨테이너·자리표시·URL·삭제 줄은 허용한다."""
    assert_check_public_push_blocks_host_home_paths_and_allows_safe_patterns(ROOT)
