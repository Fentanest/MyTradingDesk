"""공개 패키지(.gitattributes export-ignore) 점검: 제외 대상은 빠지고 제품 필수 파일은 남는다."""
from __future__ import annotations

import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MUST_EXCLUDE = (
    "AGENTS.md", "CLAUDE.md", "GEMINI.md", "PROJECT_RULES.md", "CHANGELOG.md",
    ".agents/skills/mtd-scoped-verification/SKILL.md", ".codex/config.toml",
    "docs/agent-dispatch-runbook.md", "docs/agent-ops-guide.md", "docs/review-notes.md",
    "scripts/agent_ops.py", "tests/agent_ops/test_agent_ops.py",
)
MUST_KEEP = (
    "README.md", "NOTICE", "LICENSES/Apache-2.0.txt", "docker-compose.yml", ".env.example",
    "scripts/deploy-compose.sh", "scripts/init-dev-env.sh", "docs/deployment-runbook.md",
    "docs/project-contracts.md", "apps/tradingagents/LICENSE",
)


def _public_files() -> set[str]:
    listed = subprocess.run(["git", "ls-files", "-z"], cwd=ROOT, check=True, capture_output=True).stdout
    attrs = subprocess.run(["git", "check-attr", "--stdin", "-z", "export-ignore"], cwd=ROOT, input=listed,
                           check=True, capture_output=True).stdout.split(b"\0")
    ignored = {attrs[i].decode() for i in range(0, len(attrs) - 2, 3) if attrs[i + 2] == b"set"}
    return {p.decode() for p in listed.split(b"\0") if p} - ignored


def test_excluded_paths_absent_and_product_files_kept():
    public = _public_files()
    assert not [p for p in MUST_EXCLUDE if p in public]
    assert not [p for p in public if p.startswith(("docs/jobs/", ".sol-logs/", ".claude/", "docs/agent-"))]
    assert [p for p in MUST_KEEP if p not in public] == []


def test_public_text_has_no_personal_traces_in_readme_and_links_resolve():
    public = _public_files()
    readme = (ROOT / "README.md").read_text(encoding="utf-8")
    assert "10.20.10.229" not in readme and "/home/better0101" not in readme
    broken = []
    for target in re.findall(r"\]\(([^)#\s]+)(?:#[^)]*)?\)", readme):
        if "://" in target or target.startswith("mailto:"):
            continue
        if not any(p == target or p.startswith(target.rstrip("/") + "/") for p in public):
            broken.append(target)
    assert broken == []
