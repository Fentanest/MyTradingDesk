"""공개 패키지(.gitattributes export-ignore) 점검: 제외 대상은 빠지고 제품 필수 파일은 남는다."""
from __future__ import annotations

import re
import subprocess
import tarfile
import io
import os
import tempfile
from pathlib import Path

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
        data = subprocess.run(["git", "archive", "--format=tar", "HEAD"], cwd=ROOT, check=True, capture_output=True).stdout
        with tarfile.open(fileobj=io.BytesIO(data)) as tar:
            _ARCHIVE = {m.name for m in tar.getmembers() if m.isfile() or m.issym()}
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
    with tempfile.TemporaryDirectory() as tmp:
        out = Path(tmp) / "mirror"
        res = subprocess.run(["bash", "scripts/package-public.sh", str(out)], cwd=ROOT, capture_output=True, text=True)
        assert res.returncode == 0, res.stderr
        head = subprocess.run(["git", "-C", str(out), "rev-parse", "--verify", "HEAD"], capture_output=True, text=True)
        assert head.returncode == 0 and len(head.stdout.strip()) == 40
        listed = subprocess.run(["git", "-C", str(out), "ls-files", "-z"], capture_output=True).stdout
        tracked = {p.decode() for p in listed.split(b"\0") if p}
        assert tracked == _public_files()
        assert not (out / "CLAUDE.md").exists() and not (out / "docs/deployment-runbook.md").exists()
        assert (out / "scripts/deploy-compose.sh").exists()


def test_package_script_ignores_inherited_repository_variables():
    """호출 환경의 GIT_DIR 등이 다른 저장소를 가리켜도 미러는 새 폴더에만 생기고 그 저장소는 바뀌지 않는다.

    `other` 는 시험이 만든 임시 저장소이며 공용 저장소는 가리키지 않는다.
    """
    names = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY")
    clean = {k: v for k, v in os.environ.items() if k not in names}

    def git(repo, *args, env=clean):
        return subprocess.run(["git", "-C", str(repo), "-c", "user.name=t", "-c", "user.email=t@example.invalid",
                               *args], env=env, check=True, capture_output=True, text=True).stdout

    with tempfile.TemporaryDirectory() as tmp:
        other, out = Path(tmp) / "other", Path(tmp) / "mirror"
        other.mkdir()
        git(other, "init", "-q")
        git(other, "commit", "-q", "--allow-empty", "-m", "base")
        (other / "pending.txt").write_text("x", encoding="utf-8")
        before = (git(other, "rev-parse", "HEAD"), git(other, "status", "--porcelain"),
                  (other / ".git/config").read_text(encoding="utf-8"))
        env = dict(clean, GIT_DIR=str(other / ".git"), GIT_WORK_TREE=str(other),
                   GIT_INDEX_FILE=str(other / ".git/index"))
        res = subprocess.run(["bash", "scripts/package-public.sh", str(out)], cwd=ROOT, env=env,
                             capture_output=True, text=True)
        assert res.returncode == 0, res.stderr
        assert (out / ".git").is_dir()
        assert (git(other, "rev-parse", "HEAD"), git(other, "status", "--porcelain"),
                (other / ".git/config").read_text(encoding="utf-8")) == before
        tracked = {p for p in git(out, "ls-files", "-z").split("\0") if p}
        assert tracked == _public_files()


def test_docs_jobs_archive_not_tracked_and_codex_config_valid_toml():
    import tomllib

    tracked_archive = subprocess.run(
        ["git", "ls-files", "docs/jobs/archive"], cwd=ROOT, check=True, capture_output=True, text=True
    ).stdout.strip()
    assert tracked_archive == ""

    codex_cfg = (ROOT / ".codex/config.toml").read_text(encoding="utf-8")
    parsed = tomllib.loads(codex_cfg)
    assert parsed.get("sandbox_workspace_write", {}).get("network_access") is True
    assert not re.search(r"/(?:home|Users)/[A-Za-z0-9._-]+", codex_cfg)


def test_check_public_push_blocks_host_home_paths_and_allows_safe_patterns():
    """scripts/check-public-push.sh 가 호스트 홈 경로 추가를 차단하고 컨테이너·자리표시·URL·삭제 줄은 허용한다."""
    names = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY")
    clean = {k: v for k, v in os.environ.items() if k not in names}
    script_src = (ROOT / "scripts/check-public-push.sh").read_text(encoding="utf-8")
    linux_home = "/ho" + "me/alice/projects/repo"
    macos_home = "/Us" + "ers/alice/projects/repo"
    win_home = "C:\\Us" + "ers\\alice\\repo"
    file_url_home = "file:///ho" + "me/alice/repo"

    def git(repo, *args):
        return subprocess.run(
            ["git", "-C", str(repo), "-c", "user.name=t", "-c", "user.email=t@example.invalid", *args],
            env=clean, check=True, capture_output=True, text=True,
        ).stdout

    def run_check(repo, env_extra=None):
        env = dict(clean, **(env_extra or {}))
        return subprocess.run(
            ["bash", str(repo / "scripts/check-public-push.sh"), "base", "HEAD"],
            cwd=repo, env=env, capture_output=True, text=True,
        )

    with tempfile.TemporaryDirectory() as tmp:
        repo = Path(tmp) / "repo"
        (repo / "scripts").mkdir(parents=True)
        (repo / "scripts/check-public-push.sh").write_text(script_src, encoding="utf-8")
        (repo / ".env").write_text("DUMMY_API_KEY=not_a_real_secret_123456\n", encoding="utf-8")
        (repo / "notes.md").write_text(f"legacy: {linux_home}\n", encoding="utf-8")
        git(repo, "init", "-q")
        git(repo, "add", "scripts/check-public-push.sh", "notes.md")
        git(repo, "commit", "-q", "-m", "base")
        git(repo, "branch", "base")

        # 1) 허용 케이스: 기존 홈 경로 삭제 + 컨테이너/CI/자리표시/URL/슬러그 추가 -> 통과
        safe_text = "\n".join([
            "container: /ho" + "me/appuser/.cache",
            "node: /ho" + "me/node/app",
            "ci: /ho" + "me/runner/work",
            "doc: /Us" + "ers/username/.local/bin/uv",
            "shared: /Us" + "ers/Shared/cache",
            "slug: my-home-page",
            "url: https://www1.example.com/e/m/home/event/123",
            "rel: data/tradingagents/home/reports/000660.KS",
        ]) + "\n"
        (repo / "notes.md").write_text(safe_text, encoding="utf-8")
        git(repo, "add", "notes.md")
        git(repo, "commit", "-q", "-m", "sanitize old host paths")
        res = run_check(repo, {"HOME": "/ho" + "me/alice"})
        assert res.returncode == 0, res.stdout + res.stderr

        # 2) 차단 케이스: Linux / macOS / Windows / file:// / JSON 이스케이프 / WSL / Claude tmp / allowlist 접두사 / HOME 고정 / 커밋 메시지
        json_escaped = r"\/ho" + r"me\/alice\/repo"
        wsl_home = "/mnt/c/Us" + "ers/alice/repo"
        claude_tmp = "/tmp/claude-1000/-ho" + "me-alice-projects-repo"
        prefix_bypass = "/ho" + "me/user2/repo"
        custom_home = "/opt/al" + "ice"
        for label, content, msg, home_env in (
            ("linux", f"path = {linux_home}\n", "add linux path", "/ho" + "me/otheruser"),
            ("macos", f"path = {macos_home}\n", "add macos path", "/ho" + "me/otheruser"),
            ("windows", f"path = {win_home}\n", "add windows path", "/ho" + "me/otheruser"),
            ("file-url", f"link = {file_url_home}\n", "add file url", "/ho" + "me/otheruser"),
            ("json-escaped", f'{{"p":"{json_escaped}"}}\n', "add json path", "/ho" + "me/otheruser"),
            ("wsl", f"path = {wsl_home}\n", "add wsl path", "/ho" + "me/otheruser"),
            ("claude-tmp", f"tmp = {claude_tmp}\n", "add claude tmp", "/ho" + "me/otheruser"),
            ("prefix-bypass", f"path = {prefix_bypass}\n", "add user2 path", "/ho" + "me/otheruser"),
            ("custom-home-env", f"path = {custom_home}/work\n", "add custom home", custom_home),
            ("commit-msg", "clean line\n", f"ref {linux_home}", "/ho" + "me/otheruser"),
        ):
            git(repo, "checkout", "-q", "-B", f"case-{label}", "base")
            (repo / "case.md").write_text(content, encoding="utf-8")
            git(repo, "add", "case.md")
            git(repo, "commit", "-q", "-m", msg)
            res = run_check(repo, {"HOME": home_env})
            assert res.returncode == 1, f"{label} should fail: {res.stdout}\n{res.stderr}"
            assert "호스트 홈 경로" in res.stdout, f"{label}: {res.stdout}"
            assert "alice" not in res.stdout and "alice" not in res.stderr
