"""Broker host literals belong only to the approved service owners.

Authority: project-contracts, 증권사 API 직접 호출 허용 목록 (2026-10-19).
Scan executable extensions repo-wide, including untracked, non-ignored sources.
This literal gate complements credential ownership and the LS REST-only gate;
it does not claim to detect dynamically assembled hosts or enforce packet rules.
"""
from pathlib import Path
import re
import subprocess

import yaml

ROOT = Path(__file__).resolve().parents[2]
EXTENSIONS = {
    ".go", ".rs", ".py", ".sh", ".bash", ".js", ".jsx", ".ts", ".tsx",
    ".mjs", ".cjs", ".html", ".vue", ".svelte", ".yaml", ".yml", ".json",
    ".conf", ".toml", ".c", ".h", ".cpp", ".java", ".rb", ".php",
}
BROKER_HOST = re.compile(
    r"(?<![\w.-])(?:[a-z0-9-]+\.)*"
    r"(?:ls-sec\.co\.kr|koreainvestment\.com|kiwoom\.com|tossinvest\.com|tossinvestment\.com)\b",
    re.I,
)
# Service owners, not build contexts: the shared open-trading-api build context
# also contains consumers that must never acquire direct broker transports.
SERVICE_SOURCES = (
    "apps/open-trading-api/ls-coordinator/",
    "apps/open-trading-api/ls-market-feed/",
    "apps/open-trading-api/core-engine-rust/",
    "apps/open-trading-api/api-gateway-go/",
    "apps/context-service/service/",
    "apps/tradingagents/tradingagents/",
)
COMPOSE_OWNERS = {
    "ls-coordinator", "ls-market-feed", "core-engine", "api-gateway",
    "context-service", "tradingagents-web", "tradingagents-cli",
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
    "scripts/ls-socket-probe.py", "scripts/ls-investor-trkey-verify.py",
}
NON_RUNTIME_SOURCES = (
    "docs/",  # Documentation owner: specifications and historical evidence.
    "tests/",  # Test owner: offline fixtures and assertions, not shipped services.
    "apps/context-service/tests/",
    "apps/tradingagents/tests/",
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


def test_broker_hosts_are_confined_to_approved_services():
    # Include tracked files even if an ignore rule matches, plus new source
    # files. Build/dependency/log artifacts stay ignored. Tool failure is fatal.
    result = subprocess.run(
        ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"], cwd=ROOT,
        capture_output=True, text=True, check=True,
    )
    paths = [Path(name) for name in result.stdout.split("\0") if name
             and (Path(name).suffix.lower() in EXTENSIONS or Path(name).name == "Dockerfile")
             and (ROOT / name).is_file()]
    assert paths, "no executable sources selected"
    violations = []
    for path in paths:
        relative = path.as_posix()
        if relative.startswith(SERVICE_SOURCES + REFERENCE_SOURCES + NON_RUNTIME_SOURCES):
            continue
        if relative in MANUAL_DIAGNOSTICS or relative == "apps/open-trading-api/strategy_builder/kis_auth.py":
            continue  # Preserved KIS sample, not the frontend build source.
        # Some vendor headers use CP949; replacement preserves ASCII hosts.
        source = (ROOT / path).read_text(encoding="utf-8", errors="replace")
        if relative == "docker-compose.yml":
            compose = yaml.safe_load(source)
            # Host defaults are allowed only in the explicitly approved services;
            # a new service or top-level extension cannot inherit an exemption.
            for name in COMPOSE_OWNERS:
                compose["services"].pop(name)
            source = yaml.safe_dump(compose)
        if relative == "scripts/verify-api-spec-index.py":
            for url in SPEC_DOCUMENT_URLS:
                # Quoted exact literals only; a new API path must still fail.
                source = source.replace(f'"{url}"', '"documentation-url"')
        for number, line in enumerate(source.splitlines(), 1):
            if BROKER_HOST.search(line):
                violations.append(f"{relative}:{number}")
    assert not violations, "broker host outside approved service: " + ", ".join(violations)
