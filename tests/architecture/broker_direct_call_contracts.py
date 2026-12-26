"""Broker host literals belong only to the approved service owners.

Authority: project-contracts, 증권사 API 직접 호출 허용 목록 (2026-10-19).
Scan executable extensions repo-wide, including untracked, non-ignored sources.
This literal gate complements credential ownership and the LS REST-only gate;
it does not claim to detect dynamically assembled hosts or enforce packet rules.
"""
from pathlib import Path
import re
import os
import subprocess

import yaml

# 저장소 지정 환경 변수는 cwd/-C 를 무시하고 다른 저장소를 읽거나 쓴다 — 판정에 쓰는 git 호출에서 제거한다.
_GIT_REPOSITORY_ENV = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
                       "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX")


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in _GIT_REPOSITORY_ENV}

ROOT = Path(__file__).resolve().parents[2]
EXTENSIONS = {
    ".go", ".rs", ".py", ".sh", ".bash", ".js", ".jsx", ".ts", ".tsx",
    ".mjs", ".cjs", ".html", ".vue", ".svelte", ".yaml", ".yml", ".json",
    ".conf", ".toml", ".service", ".timer", ".socket", ".env", ".ini",
    ".cfg", ".properties", ".cs", ".pas", ".c", ".h", ".cpp", ".java", ".rb", ".php",
}
BROKER_HOST = re.compile(
    r"(?<![\w.])(?:(?:https?|wss?)://)?(?:[a-z0-9-]+\.)*"
    r"(?:ls-sec\.co\.kr|koreainvestment\.com|kiwoom\.com|tossinvest\.com|tossinvestment\.com)\b(?::[0-9]+)?",
    re.I,
)
# Service owners, not build contexts: the shared open-trading-api build context
# also contains consumers that must never acquire direct broker transports.
SERVICE_SOURCES = {
    "apps/open-trading-api/ls-coordinator/": "ls-coordinator",
    "apps/open-trading-api/ls-market-feed/": "ls-market-feed",
    "apps/open-trading-api/core-engine-rust/": "core-engine",
    "apps/open-trading-api/api-gateway-go/": "api-gateway",
    "apps/context-service/service/": "context-service",
    "apps/tradingagents/tradingagents/": "tradingagents-web",
}
LS_REST = "https://openapi.ls-sec.co.kr:8080"
LS_WS = "wss://openapi.ls-sec.co.kr:9443"
KIS_REST = "https://openapi.koreainvestment.com:9443"
KIS_WS = "ws://ops.koreainvestment.com:21000"
KIWOOM_REST = "https://api.kiwoom.com"
KIWOOM_WS = "wss://api.kiwoom.com:10000"
TOSS_REST = "https://openapi.tossinvest.com"
# Public stock/community readers: never grant the whole Toss domain family.
TOSS_PUBLIC = {
    "https://tossinvest.com", "https://www.tossinvest.com",
    "https://wts-info-api.tossinvest.com", "https://wts-cert-api.tossinvest.com",
}
SERVICE_ADDRESSES = {
    "ls-coordinator": {LS_REST},
    # KIS REST supplies the WS approval key; ordinary KIS queries remain forbidden.
    "ls-market-feed": {LS_WS, KIS_WS, KIS_REST},
    "core-engine": {KIS_REST, KIS_WS, LS_WS, KIWOOM_WS},
    "api-gateway": {KIS_REST, KIWOOM_REST, TOSS_REST} | TOSS_PUBLIC | {
        "tossinvest.com", "forum.tossinvest.com",  # Public media host validation.
        "https://wts-api.tossinvest.com", # TOSSWEB exact read-only gate in handlers/toss_web.go.
    },
    "context-service": TOSS_PUBLIC,
    "tradingagents-web": TOSS_PUBLIC,
    "tradingagents-cli": TOSS_PUBLIC,
}
# Exact existing configuration exceptions, not service-wide permissions.
SOURCE_ADDRESS_EXCEPTIONS = {
    # TOSSWEB exact comparisons, plus a rejected HTTP URL in an offline transport test.
    "apps/open-trading-api/api-gateway-go/handlers/toss_web.go": {"www.tossinvest.com", "wts-api.tossinvest.com", "wts-cert-api.tossinvest.com"},
    "apps/open-trading-api/api-gateway-go/handlers/toss_web_test.go": {"http://wts-cert-api.tossinvest.com", "www.tossinvest.com"},
    # Core fill owner: Kiwoom OAuth for WS LOGIN only (issue_kiwoom_token).
    "apps/open-trading-api/core-engine-rust/src/watch_bot/fill_runtime.rs": {KIWOOM_REST},
    # Gateway config owner: retained shared KIS config field; no WS sender here.
    "apps/open-trading-api/api-gateway-go/config/config.go": {KIS_WS},
    # Deployment owner: shared public endpoint defaults, no credentials/calls.
    ".env.example": {LS_REST, LS_WS, KIS_REST, KIS_WS, KIWOOM_REST, KIWOOM_WS, TOSS_REST},
    # Shared Toss adapter core: public community/market readers only (no broker transport).
    "apps/py-shared/mtd_shared/kr_toss_core.py": TOSS_PUBLIC,
}
# Broker sample owner: archived/reference code, excluded from active builds.
# Enumerate existing sample roots rather than granting an examples_* wildcard.
REFERENCE_SOURCES = (
    "apps/open-trading-api/examples_llm/",
    "apps/open-trading-api/examples_user/",
    "apps/open-trading-api/examples_ws/",
    "apps/open-trading-api/legacy/",
    "apps/open-trading-api/MCP/",
)
MANUAL_DIAGNOSTICS = {
    # Operations owner: manual only, with feed stopped under deployment runbook.
    "scripts/ls-socket-probe.py",
    "scripts/toss-web-login.py", # TOSSWEB operator QR login only; no unattended renewal.
}
NON_RUNTIME_SOURCES = (
    "docs/",  # Documentation owner: specifications and historical evidence.
    "tests/",  # Test owner: offline fixtures and assertions, not shipped services.
    "apps/context-service/tests/",
    "apps/tradingagents/tests/",
    "apps/py-shared/tests/",  # Shared adapter unit-test fixtures, not shipped services.
    "apps/tradingagents/samples/",  # Captured HTML/JS evidence, not execution input.
    "apps/open-trading-api/contracts/fixtures/",
)
# Specification tooling owner: public documentation downloads, no broker API
# operations. Exempt these exact URLs only, never the whole script or hostname.
SPEC_DOCUMENT_URLS = (
    "https://developers.tossinvest.com/docs",
    "https://openapi.tossinvest.com/openapi-docs/latest/openapi.json",
    "https://openapi.tossinvest.com/openapi-docs/latest/asyncapi.json",
    "https://openapi.tossinvest.com/openapi-docs/overview.md",
    "https://openapi.tossinvest.com/openapi-docs/latest/api-reference/README.md",
    "https://openapi.kiwoom.com/guide/apiguide?dummyVal=0",
    "https://openapi.ls-sec.co.kr/apiservice",
    "https://apiportal.koreainvestment.com/apiservice-summary",
)


def repository_files():
    """Tracked plus non-ignored new files; ignored logs/copies are never inputs."""
    result = subprocess.run(
        ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"], cwd=ROOT,
        capture_output=True, text=True, check=True, env=_git_env(),
    )
    return [Path(name) for name in result.stdout.split("\0")
            if name and (ROOT / name).is_file()]


def executable_source(path):
    return (path.suffix.lower() in EXTENSIONS or path.name.startswith(".env")
            or path.name == "Dockerfile" or path.name.startswith("Dockerfile."))


def test_broker_hosts_are_confined_to_approved_services():
    paths = [path for path in repository_files() if executable_source(path)]
    assert paths, "no executable sources selected"
    violations = []

    def inspect(source, location, allowed):
        for number, line in enumerate(source.splitlines(), 1):
            for match in BROKER_HOST.finditer(line):
                if match.group().lower() not in allowed:
                    violations.append(f"{location}:{number} ({match.group()})")

    for path in paths:
        relative = path.as_posix()
        if relative.startswith(REFERENCE_SOURCES + NON_RUNTIME_SOURCES):
            continue
        if relative in MANUAL_DIAGNOSTICS:
            continue
        source = (ROOT / path).read_text(encoding="utf-8", errors="replace")
        if relative == "apps/open-trading-api/contracts/cost-pricing-defaults.json":
            # 근거 출처 표기: source_url values cite fee documentation, not call
            # targets. Keep every other field and all executable sources scanned.
            source = re.sub(r'("source_url"\s*:\s*)"(?:[^"\\]|\\.)*"',
                            r'\1"evidence-citation"', source)
        if relative == "docker-compose.yml":
            compose = yaml.safe_load(source)
            # Inspect each service, including approved owners, against its scope.
            for name, config in compose.pop("services").items():
                allowed = SERVICE_ADDRESSES.get(name, set())
                inspect(yaml.safe_dump(config), f"{relative}:services.{name}", allowed)
            inspect(yaml.safe_dump(compose), relative, set())
            continue
        if relative == "scripts/verify-api-spec-index.py":
            for url in SPEC_DOCUMENT_URLS:
                source = source.replace(f'"{url}"', '"documentation-url"')
        owner = next((name for prefix, name in SERVICE_SOURCES.items()
                      if relative.startswith(prefix)), None)
        allowed = SERVICE_ADDRESSES.get(owner, set()) | SOURCE_ADDRESS_EXCEPTIONS.get(relative, set())
        inspect(source, relative, allowed)
    assert not violations, "broker address outside approved service scope: " + ", ".join(violations)
