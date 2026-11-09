# WTS exact domain mounts and broker credential ownership.
# Archive writers belong outside this stack.
from __future__ import annotations

import csv
import importlib.util
import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path

import pytest
import yaml

from .conftest import normalize_source
import shlex

ROOT = Path(__file__).resolve().parents[2]


def _load_compose() -> dict:
    compose_path = ROOT / "docker-compose.yml"
    return yaml.safe_load(compose_path.read_text(encoding="utf-8"))


def test_every_compose_built_image_carries_the_source_revision_label():
    services = _load_compose()["services"]
    built = {name: service for name, service in services.items() if "build" in service}
    assert built

    checked_dockerfiles: set[Path] = set()
    for name, service in built.items():
        build = service["build"]
        assert (
            build.get("args", {}).get("VCS_REF") == "${IMAGE_REVISION:-unversioned}"
        ), name
        context = (ROOT / build["context"]).resolve()
        dockerfile = (context / build.get("dockerfile", "Dockerfile")).resolve()
        source = dockerfile.read_text(encoding="utf-8")
        instructions = [shlex.split(line) for line in source.replace("\\\n", "").splitlines()
                        if re.match(r"\s*(?:ARG|LABEL)\b", line)]
        assert ["ARG", "VCS_REF=unversioned"] in instructions, dockerfile
        # Variable expansion is semantic: single quotes preserve literal $ text.
        assert any("org.opencontainers.image.revision=${VCS_REF}" in shlex.split(line)[1:]
                   and not re.search(r"'[^']*\$\{VCS_REF\}[^']*'", line)
                   for line in source.replace("\\\n", "").splitlines()
                   if re.match(r"\s*LABEL\b", line)), dockerfile
        checked_dockerfiles.add(dockerfile)

    assert len(checked_dockerfiles) == 8


def test_source_build_allowlist_matches_compose_and_has_one_builder_per_image():
    compose = _load_compose()
    services = compose["services"]
    canonical_images = compose["x-source-images"]
    allowlist_path = ROOT / "scripts/source-build-images.tsv"
    with allowlist_path.open(encoding="utf-8", newline="") as handle:
        rows = list(csv.reader(handle, delimiter="\t"))

    assert all(len(row) == 3 for row in rows)
    allowlist = {service: (image_owner, role) for service, image_owner, role in rows}
    assert len(rows) == len(allowlist) == 10
    assert len(canonical_images) == 9
    built = {name: service for name, service in services.items() if "build" in service}
    assert set(allowlist) == set(built)
    for name, service in built.items():
        image_owner, role = allowlist[name]
        assert image_owner in canonical_images, name
        assert service["image"] == canonical_images[image_owner], name
        assert role in {"build", "shared"}, name
        assert services[image_owner]["image"] == service["image"], name
        assert allowlist[image_owner][1] == "build", name

    images = {service["image"] for service in built.values()}
    assert len(images) == 9
    for image in images:
        roles = [
            allowlist[name][1]
            for name, service in built.items()
            if service["image"] == image
        ]
        assert roles.count("build") == 1, image
    assert allowlist["tradingagents-cli"] == ("tradingagents-web", "shared")
    assert all(image.startswith("fentanest/mytradingdesk-") and image.endswith(":${IMAGE_TAG:-latest}") for image in images)
    assert {service.get("pull_policy") for service in built.values()} == {"missing"}


def test_deploy_path_rejects_an_external_revision_before_compose_build():
    script = ROOT / "scripts/deploy-compose.sh"
    assert os.access(script, os.X_OK)
    source = script.read_text(encoding="utf-8")
    revision_command = re.search(r'(?m)^\s*EXPECTED_REVISION=("?)\$\((.*?)\)\1', source, re.S)
    assert revision_command and shlex.split(revision_command[2]) == ["git", "rev-parse", "--verify", "HEAD"]
    assert any(shlex.split('git cat-file -e "${EXPECTED_REVISION}^{commit}"', posix=False) == shlex.split(line.strip(), posix=False, comments=True)[:4]
               for line in source.replace("\\\n", "").splitlines() if re.match(r"\s*git\s+cat-file\b", line)
               and not re.search(r"'[^']*\$\{EXPECTED_REVISION\}[^']*'", line))
    assert any(shlex.split(line, posix=False, comments=True) == ["export", 'IMAGE_REVISION="${EXPECTED_REVISION}"']
               for line in source.replace("\\\n", "").splitlines() if re.match(r"\s*export\s+IMAGE_REVISION=", line)
               and not re.search(r"'[^']*\$\{EXPECTED_REVISION\}[^']*'", line))
    assert "source-build-images.tsv" in source

    env = os.environ.copy()
    env["IMAGE_REVISION"] = "not-a-real-commit"
    result = subprocess.run(
        ["bash", str(script), "--check"],
        cwd=ROOT,
        env=env,
        text=True,
        capture_output=True,
        check=False,
    )
    assert result.returncode == 2
    assert "actual HEAD와 다릅니다" in result.stderr


def test_deploy_stages_coordinator_until_ready():
    source = (ROOT / "scripts/deploy-compose.sh").read_text(encoding="utf-8")
    materialize = "materialize-owner-secret-files.py\" --fingerprints"
    staged = "compose up -d --no-deps ls-coordinator"
    ready = "wait_for_coordinator_ready"
    full = 'compose up -d --wait --wait-timeout "${COMPOSE_WAIT_TIMEOUT:-600}"'

    assert staged in source
    assert ready in source
    assert full in source
    deploy_case = source.index("  deploy)")
    assert deploy_case < source.index(materialize, deploy_case) < source.index(staged, deploy_case)
    assert source.index(staged, deploy_case) < source.index(ready, deploy_case)
    assert source.index(ready, deploy_case) < source.index(full, deploy_case)


def test_manual_image_build_path_always_passes_the_actual_revision():
    source = (ROOT / "scripts/build-images.sh").read_text(encoding="utf-8")
    push_source = (ROOT / "scripts/push-images.sh").read_text(encoding="utf-8")
    deploy_source = (ROOT / "scripts/deploy-compose.sh").read_text(encoding="utf-8")
    assert "DEPLOY_ARGS=(--build-only)" in source
    assert "LIST_ARGS=(--list-images)" in push_source
    revision_command = re.search(r'(?m)^\s*EXPECTED_REVISION=("?)\$\((.*?)\)\1', deploy_source, re.S)
    assert revision_command and shlex.split(revision_command[2]) == ["git", "rev-parse", "--verify", "HEAD"]
    assert any(shlex.split(line, posix=False, comments=True) == ["export", 'IMAGE_REVISION="${EXPECTED_REVISION}"']
               for line in deploy_source.replace("\\\n", "").splitlines() if re.match(r"\s*export\s+IMAGE_REVISION=", line)
               and not re.search(r"'[^']*\$\{EXPECTED_REVISION\}[^']*'", line))
    assert "source-build-images.tsv" in deploy_source
    compose_source = (ROOT / "docker-compose.yml").read_text(encoding="utf-8")
    for legacy in ("IMAGE_NAMESPACE", "IMAGE_PULL_POLICY", "NO_CACHE"):
        assert f"${{{legacy}" not in compose_source
    for script_source in (source, push_source):
        assert "mytradingdesk-kis-api-gateway" not in script_source
        assert "mytradingdesk-tradingagents-web" not in script_source


def test_image_overrides_are_cli_only_and_preserve_10_service_9_image_contract(tmp_path):
    # SPLIT-INTEG6: --check renders real Compose config without a daemon. A
    # linked worktree need not contain the operator's .env; never copy secrets.
    # Copy the exact deploy inputs and give only Git reads the source checkout.
    for relative in ("scripts/deploy-compose.sh", "scripts/source-build-images.tsv", "docker-compose.yml"):
        target = tmp_path / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(ROOT / relative, target)
    (tmp_path / ".env").write_text("# synthetic contract environment\n", encoding="utf-8")
    env = os.environ.copy()
    env["GIT_DIR"] = subprocess.check_output(
        ["git", "rev-parse", "--absolute-git-dir"], cwd=ROOT, text=True
    ).strip()
    env["GIT_WORK_TREE"] = str(ROOT)
    script = tmp_path / "scripts/deploy-compose.sh"
    result = subprocess.run(
        [
            "bash",
            str(script),
            "--check",
            "--namespace",
            "local/contract",
            "--tag",
            "test-tag",
        ],
        cwd=tmp_path,
        env=env,
        text=True,
        capture_output=True,
        check=False,
    )
    assert result.returncode == 0, result.stderr
    assert "services=10 images=9" in result.stdout

    env["IMAGE_TAG"] = "ambient-tag"
    rejected = subprocess.run(
        ["bash", str(script), "--check"],
        cwd=ROOT,
        env=env,
        text=True,
        capture_output=True,
        check=False,
    )
    assert rejected.returncode == 2
    assert "명시적 CLI 인자" in rejected.stderr


def test_dev_init_derives_bind_directories_and_delegates_secret_provisioning():
    script = ROOT / "scripts/init-dev-env.sh"
    source = script.read_text(encoding="utf-8")

    assert os.access(script, os.X_OK)
    assert "--profile '*'" in source
    assert "config --format json" in source
    assert 'volume.get("type") != "bind"' in source
    assert "source.relative_to(project_root)" in source
    assert any('"${PROJECT_ROOT}/scripts/provision-runtime-secrets.sh"' in shlex.split(line, posix=False, comments=True)
               for line in source.replace("\\\n", "").splitlines()
               if "provision-runtime-secrets.sh" in line and not line.lstrip().startswith("#")
               and not re.search(r"'[^']*\$\{PROJECT_ROOT\}[^']*'", line))
    assert any('"${PROJECT_ROOT}/scripts/materialize-owner-secret-files.py"' in shlex.split(line, posix=False, comments=True)
               for line in source.replace("\\\n", "").splitlines()
               if "materialize-owner-secret-files.py" in line and not line.lstrip().startswith("#")
               and not re.search(r"'[^']*\$\{PROJECT_ROOT\}[^']*'", line))
    assert "token_hex" not in source
    assert any(shlex.split('install -m 0640 "${PROJECT_ROOT}/.env.example"', posix=False) == shlex.split(line.strip(), posix=False, comments=True)[:4]
               for line in source.replace("\\\n", "").splitlines() if line.strip().startswith("install")
               and not re.search(r"'[^']*\$\{PROJECT_ROOT\}[^']*'", line))
    assert any(shlex.split('[[ ! -e "${PROJECT_ROOT}/.env" ]]', posix=False) == shlex.split(condition, posix=False, comments=True)
               for condition in re.findall(r"(?m)^[ \t]*if\s+(\[\[[\s\S]*?\]\])", source)
               if not re.search(r"'[^']*\$\{PROJECT_ROOT\}[^']*'", condition))

    compose = _load_compose()
    local_bind_defaults: set[str] = set()
    for service in compose["services"].values():
        for volume in service.get("volumes", []):
            env_default = re.match(r"\$\{[^}:]+:-([^}]+)\}", volume)
            if env_default:
                local_bind_defaults.add(env_default.group(1))
            elif volume.startswith("./"):
                local_bind_defaults.add(volume.split(":", 1)[0])
    assert local_bind_defaults
    for bind_default in local_bind_defaults:
        assert bind_default not in source


def test_runtime_secret_provisioning_owns_portfolio_hmac_without_printing_values():
    source = (ROOT / "scripts/provision-runtime-secrets.sh").read_text(encoding="utf-8")

    assert "PORTFOLIO_ACCOUNT_HMAC_HOST_FILE" in source
    assert "portfolio-account-hmac-key" in source
    assert 'provision "$PORTFOLIO_HMAC_SECRET"' in source
    assert "secrets.token_hex(32)" in source
    assert "values not displayed" in source

    materializer = (ROOT / "scripts/materialize-owner-secret-files.py").read_text(
        encoding="utf-8"
    )
    assert normalize_source('"tradingagents-web": TRADINGAGENTS_MAPPING', language="python") in normalize_source(materializer, language="python")
    assert normalize_source('"tradingagents-cli": TRADINGAGENTS_MAPPING', language="python") in normalize_source(materializer, language="python")
    assert normalize_source('"context-service": CONTEXT_SERVICE_MAPPING', language="python") in normalize_source(materializer, language="python")
    assert normalize_source('"context-service": Path("context-service/credentials")', language="python") in normalize_source(materializer, language="python")


def test_compose_keeps_wts_go_rust_boundaries_without_backtest_services():
    compose = _load_compose()
    services = compose["services"]

    assert "lean-backtester" not in services
    assert "backtester-ui" not in services
    assert "api-gateway" in services
    assert "core-engine" in services
    assert "context-service" in services
    assert "tradingagents-web" in services
    assert "workspace-ui" in services
    assert "watch-bot-live-ui" in services
    assert "strategy-builder-ui" not in services
    assert "trading-ui" not in services
    assert "watch-bot-dry-ui" not in services

    gateway_env = services["api-gateway"]["environment"]
    tradingagents_env = services["tradingagents-web"]["environment"]
    workspace_build_args = services["workspace-ui"]["build"]["args"]
    workspace_env = services["workspace-ui"]["environment"]
    watchbot_live_build_args = services["watch-bot-live-ui"]["build"]["args"]
    watchbot_live_env = services["watch-bot-live-ui"]["environment"]
    core_engine_env = services["core-engine"]["environment"]

    assert gateway_env["RUST_ENGINE_URL"] == "http://core-engine:2998"
    assert "LEAN_BACKTESTER_URL" not in gateway_env
    assert gateway_env["CONTEXT_SERVICE_URL"] == "http://context-service:8003"
    assert (
        gateway_env["TRADINGAGENTS_WEB_URL"] == "http://tradingagents-web:2999/agents"
    )
    assert gateway_env["LS_COORDINATOR_URL"] == "http://ls-coordinator:2996"
    assert gateway_env["REDIS_URL"] == "redis://redis:6379/0"
    assert (
        gateway_env["PORTFOLIO_ACCOUNT_HMAC_KEY_FILE"]
        == "/run/secrets/api-gateway/portfolio-account-hmac-key"
    )
    assert "env_file" not in services["api-gateway"]
    assert "env_file" not in services["tradingagents-web"]
    assert "env_file" not in services["tradingagents-cli"]
    assert "env_file" not in services["context-service"]
    assert gateway_env["API_GATEWAY_CREDENTIALS_DIR"] == "/run/secrets/api-gateway"
    # REST collection budgets remain until P4; WTS uses only PROD credentials.
    assert gateway_env["KIS_COLLECTION_RPS"] == "${KIS_COLLECTION_RPS:-10}"
    assert gateway_env["KIS_PROD_COLLECTION_PERCENT"] == "${KIS_PROD_COLLECTION_PERCENT:-50}"
    assert "KIS_WS_APP_2" not in gateway_env and "KIS_WS_SEC_2" not in gateway_env
    assert (
        tradingagents_env["TRADINGAGENTS_CREDENTIALS_DIR"]
        == "/run/secrets/tradingagents-web"
    )
    cli_env = services["tradingagents-cli"]["environment"]
    assert cli_env["TRADINGAGENTS_CREDENTIALS_DIR"] == "/run/secrets/tradingagents-cli"
    assert (
        cli_env["TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES"]
        == "${TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES:-}"
    )
    context_env = services["context-service"]["environment"]
    assert context_env["CONTEXT_SERVICE_CREDENTIALS_DIR"] == "/run/secrets/context-service"
    assert (
        context_env["CONTEXT_SERVICE_REQUIRED_CREDENTIAL_FILES"]
        == "${CONTEXT_SERVICE_REQUIRED_CREDENTIAL_FILES:-}"
    )
    forbidden_gateway_env = {
        "KIS_PROD_APP",
        "KIS_PROD_SEC",
        "KIS_HTS_ID",
        "KIS_PROD_ACCOUNT",
        "KIWOOM_PROD_APP_KEY",
        "KIWOOM_PROD_SECRET_KEY",
        "KIWOOM_PROD_ACCOUNT",
        "LS_PROD_ACCOUNT",
        "LS_PROD_ACCOUNT_PASSWORD",
        "TOSSINVEST_PROD_APP_KEY",
        "TOSSINVEST_PROD_SECRET_KEY",
    }
    assert forbidden_gateway_env.isdisjoint(gateway_env)
    assert not any(
        key.endswith(("_API_KEY", "_SECRET", "_PASSWORD", "_ACCOUNT"))
        for key in tradingagents_env
    )
    context_credential_names = {
        "BOK_ECOS_API_KEY",
        "FINNHUB_API_KEY",
        "FRED_API_KEY",
        "KRX_OPENAPI_KEY",
        "OPENDART_API_KEY",
        "SEC_API_USER_AGENT",
    }
    assert context_credential_names.isdisjoint(context_env)
    assert tradingagents_env["CONTEXT_SERVICE_URL"] == "http://context-service:8003"
    assert tradingagents_env["OPEN_TRADING_API_BASE_URL"] == "http://api-gateway:2997"
    assert workspace_build_args["NEXT_PUBLIC_APP_FLAVOR"] == "workspace"
    assert workspace_build_args["NEXT_PUBLIC_BASE_PATH"] == "/trading"
    assert workspace_build_args["NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND"] == "dry-run"
    assert (
        workspace_build_args["NEXT_PUBLIC_WATCH_BOT_API_PREFIX"]
        == "/api/auto-trading/dry-run"
    )
    assert (
        workspace_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS"]
        == "${WATCH_BOT_DEFAULT_LIMIT_BASIS:-evaluation}"
    )
    assert (
        workspace_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_AMOUNT:-0}"
    )
    assert (
        workspace_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT:-0}"
    )
    assert workspace_env["NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND"] == "dry-run"
    assert (
        workspace_env["NEXT_PUBLIC_WATCH_BOT_API_PREFIX"] == "/api/auto-trading/dry-run"
    )
    assert (
        workspace_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS"]
        == "${WATCH_BOT_DEFAULT_LIMIT_BASIS:-evaluation}"
    )
    assert (
        workspace_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_AMOUNT:-0}"
    )
    assert (
        workspace_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT:-0}"
    )
    assert watchbot_live_build_args["NEXT_PUBLIC_APP_FLAVOR"] == "watchbot"
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND"] == "live-order"
    )
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_API_PREFIX"]
        == "/api/auto-trading/live-order"
    )
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS"]
        == "${WATCH_BOT_DEFAULT_LIMIT_BASIS:-evaluation}"
    )
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_AMOUNT:-0}"
    )
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT:-0}"
    )
    assert watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND"] == "live-order"
    assert (
        watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_API_PREFIX"]
        == "/api/auto-trading/live-order"
    )
    assert (
        watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS"]
        == "${WATCH_BOT_DEFAULT_LIMIT_BASIS:-evaluation}"
    )
    assert (
        watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_AMOUNT:-0}"
    )
    assert (
        watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT:-0}"
    )
    assert core_engine_env["API_GATEWAY_INTERNAL_URL"] == "http://api-gateway:2997"
    assert core_engine_env["CONTEXT_SERVICE_URL"] == "http://context-service:8003"
    assert core_engine_env["LS_COORDINATOR_URL"] == "http://ls-coordinator:2996"
    # 단일 진입 계약: 웹 트래픽은 web-gateway(8080) 하위 경로만 쓴다. UI·피드·
    # 스크리너의 host publish는 폐기됐고, 게이트웨이/엔진/저장소는 호스트 진단
    # 전용 127.0.0.1 바인딩으로만 남는다(LAN 노출 금지).
    for retired in [
        "workspace-ui",
        "watch-bot-live-ui",
        "tradingagents-web",
        "ls-market-feed",
    ]:
        assert "ports" not in services[retired], retired
    assert services["api-gateway"]["ports"] == ["127.0.0.1:2997:2997"]
    assert services["core-engine"]["ports"] == ["127.0.0.1:2998:2998"]
    assert services["redis"]["ports"] == ["127.0.0.1:${REDIS_PORT:-6379}:6379"]
    assert services["postgres"]["ports"] == ["127.0.0.1:${POSTGRES_PORT:-5432}:5432"]
    assert services["web-gateway"]["ports"] == ["127.0.0.1:${WEB_GATEWAY_PORT:-8080}:8080"]
    web_deps = services["web-gateway"]["depends_on"]
    assert "workspace-ui" in web_deps
    assert "watch-bot-live-ui" in web_deps
    assert "strategy-builder-ui" not in web_deps
    assert "trading-ui" not in web_deps
    assert "watch-bot-dry-ui" not in web_deps

    gateway_deps = services["api-gateway"]["depends_on"]
    assert gateway_deps["core-engine"]["condition"] == "service_healthy"
    assert "lean-backtester" not in gateway_deps
    assert "backtester-ui" not in web_deps
    assert gateway_deps["tradingagents-web"]["condition"] == "service_healthy"
    assert gateway_deps["context-service"]["condition"] == "service_healthy"


def test_track_d_volume_cutover_uses_app_roots_and_exact_domain_mounts():
    compose = _load_compose()
    services = compose["services"]

    # SPLIT P3-f: context/TradingAgents consume the core cache API; neither
    # equity nor index store mounts belong to these three consumers anymore.
    # W-U27 removes candle/backtest mounts; WTS exact mounts remain.
    expected = {
        "context-service": {
            "./data/secrets/context-service/credentials:/run/secrets/context-service:ro",
            "${CONTEXT_SERVICE_DATA_DIR:-./data/context-service}:/app/data",
            "${DIAGNOSTICS_DATA_DIR:-./data/diagnostics}/context-service:/app/data/diagnostics",
            "${TRADINGAGENTS_TOSS_EXPORTS_DIR:-./data/tradingagents/toss-exports}:/app/data/toss-exports:ro",
        },
        "tradingagents-web": {
            "${TRADINGAGENTS_DATA_DIR:-./data/tradingagents}:/app/data",
            "${TRADINGAGENTS_TOSS_EXPORTS_DIR:-./data/tradingagents/toss-exports}:/app/data/toss-exports:ro",
            "./data/secrets/tradingagents-web:/run/secrets/tradingagents-web:ro",
        },
        "tradingagents-cli": {
            "${TRADINGAGENTS_DATA_DIR:-./data/tradingagents}:/app/data",
            "${TRADINGAGENTS_TOSS_EXPORTS_DIR:-./data/tradingagents/toss-exports}:/app/data/toss-exports:ro",
            "./data/secrets/tradingagents-cli:/run/secrets/tradingagents-cli:ro",
        },
        "ls-coordinator": {
            "${OPERATIONS_DATA_DIR:-./data/operations}:/app/data",
            "./data/secrets/ls-coordinator/credentials:/run/secrets/ls-coordinator-credentials:ro",
        },
        "api-gateway": {
            "${API_GATEWAY_DATA_DIR:-./data/api-gateway}:/app/data",
            "${SHARED_DATA_DIR:-./data/shared}:/app/data/shared",
            "${SHARED_DATA_DIR:-./data/shared}/last-known-quotes:/app/data/shared/last-known-quotes:ro",
            "${DIAGNOSTICS_DATA_DIR:-./data/diagnostics}:/app/data/diagnostics",
            "${STRATEGY_BUILDER_DATA_DIR:-./data/strategy-builder}:/app/data/strategy-builder",
            "./data/secrets/api-gateway:/run/secrets/api-gateway:ro",
        },
        "core-engine": {
            "${CORE_ENGINE_DATA_DIR:-./data/core-engine}:/app/data",
            "${SHARED_DATA_DIR:-./data/shared}:/app/data/shared",
            "${SHARED_DATA_DIR:-./data/shared}/writer-authority:/app/data/shared/writer-authority:ro",
            "${OPERATIONS_DATA_DIR:-./data/operations}:/app/data/operations:ro",
            "./data/secrets/core-engine:/run/secrets/core-engine:ro",
        },
        "postgres": {
            "${POSTGRES_DATA_DIR:-./data/postgres}:/app/data",
        },
        "ls-market-feed": {
            "${SHARED_DATA_DIR:-./data/shared}:/app/data/shared:ro",
            "${SHARED_DATA_DIR:-./data/shared}/last-known-quotes:/app/data/shared/last-known-quotes:rw",
            "${SHARED_DATA_DIR:-./data/shared}/writer-authority:/app/data/shared/writer-authority:rw",
            # N16-C1A: feed-owned IJ_ index observation journal (sole writer).
            "${SHARED_DATA_DIR:-./data/shared}/index-observations:/app/data/shared/index-observations:rw",
            "${LS_FEED_AUTHORITY_DATA_DIR:-./data/ls-feed-authority}:/app/data/authority:rw",
        },
    }
    for service, mounts in expected.items():
        assert set(services[service].get("volumes", [])) == mounts, service

    compose_text = (ROOT / "docker-compose.yml").read_text(encoding="utf-8")
    for service in services.values():
        assert all(
            "data/open-trading-api" not in mount for mount in service.get("volumes", [])
        )
    assert services["postgres"]["environment"]["PGDATA"] == "/app/data"
    assert "volumes" not in services["redis"]
    assert "anonymous `/data` mount" in compose_text

    context_env = services["context-service"]["environment"]
    assert context_env["TOSSINVEST_COMMUNITY_EXPORT_DIR"] == "/app/data/toss-exports"
    assert context_env["TOSSINVEST_COMMUNITY_EXPORT_PATH"] == ""
    assert context_env["CORE_ENGINE_URL"] == "http://core-engine:2998"
    assert (
        services["tradingagents-web"]["environment"]["CORE_ENGINE_URL"]
        == "http://core-engine:2998"
    )

    feed_env = services["ls-market-feed"]["environment"]
    assert feed_env["KIS_HTS_ID"] == "${KIS_HTS_ID:-}"
    assert "KIS_HTS_ID" not in services["api-gateway"]["environment"]
    assert feed_env["LS_FEED_DATA_ROOT"] == "/app/data/shared/catalog/us"
    assert (
        feed_env["LS_FEED_WATCHLIST_ROOT"]
        == "/app/data/shared/market-trends/watchlists"
    )


def test_ls_market_feed_uses_explicit_config_and_coordinator_secret_only():
    feed = _load_compose()["services"]["ls-market-feed"]

    assert "env_file" not in feed
    assert set(feed["secrets"]) == {"ls_coordinator_market_feed"}
    assert feed["environment"]["LS_COORDINATOR_AUTH_SECRET_FILE"] == (
        "/run/secrets/ls_coordinator_market_feed"
    )


def test_track_d_entrypoints_and_defaults_stay_inside_exact_mounts():
    tradingagents_entrypoint = (
        ROOT / "apps/tradingagents/docker-entrypoint.sh"
    ).read_text(encoding="utf-8")
    assert (
        'chown -R "${TARGET_UID}:${TARGET_GID}" "${TRADING_HOME}"'
        not in tradingagents_entrypoint
    )
    for child in ["reports", "cache", "memory", "state"]:
        assert f'"${{TRADING_HOME}}/{child}"' in tradingagents_entrypoint
    assert '"${TRADING_HOME}/toss-exports"' not in tradingagents_entrypoint


    strategies = (
        ROOT / "apps/open-trading-api/api-gateway-go/handlers/strategies.go"
    ).read_text(encoding="utf-8")
    assert normalize_source('return "/app/data/shared/strategies"') in normalize_source(strategies)
    assert normalize_source('dirs = append(dirs, "/opt/mytradingdesk/default-templates")') in normalize_source(strategies)


def test_workspace_routes_stay_synchronized_across_registry_gateway_and_entry():
    registry = (
        ROOT / "apps/open-trading-api/frontend-shared/src/nav/services.ts"
    ).read_text(encoding="utf-8")
    nginx = (ROOT / "apps/web-gateway/nginx.conf").read_text(encoding="utf-8")
    entry = (ROOT / "apps/web-gateway/html/index.html").read_text(encoding="utf-8")

    for path in [
        "/trading",
        "/trading/builder",
        "/trading/watch-bot",
        "/trading/markets/agents",
        "/watch-live",
    ]:
        assert f'path: "{path}"' in registry
        assert path in entry
    # W-INTEG-FIX: the first-screen cards repeat the shared menu wording.
    cards = re.findall(r'label: "([^"]+)", desc: "([^"]+)"', entry)
    assert len(cards) == 5
    for label, desc in cards:
        assert f'label: "{label}",\n    description: "{desc}"' in registry, (label, desc)

    assert "http://workspace-ui:3000" in nginx
    assert "http://watch-bot-live-ui:3000" in nginx
    assert "http://strategy-builder-ui:3000" not in nginx
    assert "http://trading-ui:3000" not in nginx
    assert "http://watch-bot-dry-ui:3000" not in nginx
    lexer = shlex.shlex(nginx, posix=True, punctuation_chars="{};")
    lexer.whitespace_split = True
    tokens = list(lexer)  # shlex excludes # comments and retains directive values.
    return_starts = [i for i, token in enumerate(tokens) if token == "return"]
    redirects = []
    for start in return_starts:
        end = next((i for i in range(start + 1, len(tokens)) if tokens[i] == ";"), None)
        assert end is not None, "unterminated nginx return"
        words = tokens[start:end]
        assert len(words) in (2, 3) and words[1].isdigit(), "unparsed nginx return"
        redirects.append((int(words[1]), words[2] if len(words) == 3 else ""))
    assert len(redirects) == len(return_starts)
    assert any(int(status) == 308 and path.startswith("/trading/builder")
               for status, path in redirects)
    assert any(int(status) == 308 and path.startswith("/trading/watch-bot")
               for status, path in redirects)


def test_web_gateway_denies_core_direct_access():
    # No current UI/WS/SSE consumer needs a direct core route: the read allowlist
    # is empty. Both the bare path and all descendants must stop at nginx.
    nginx = (ROOT / "apps/web-gateway/nginx.conf").read_text(encoding="utf-8")
    lexer = shlex.shlex(nginx, posix=True, punctuation_chars="{};")
    lexer.whitespace_split = True
    tokens = list(lexer)
    core_locations = []
    for start, token in enumerate(tokens):
        if token != "location":
            continue
        opening = tokens.index("{", start + 1)
        selector = tokens[start + 1:opening]
        if any("/core" in word for word in selector):
            core_locations.append(selector)
            assert tokens[opening + 1:opening + 5] == ["return", "404", ";", "}"]
    # ^~ keeps regex locations from taking over; disallow exact child exceptions.
    assert core_locations == [["=", "/core"], ["^~", "/core/"]]
    assert not any("core-engine" in token or ":2998" in token for token in tokens)


def test_web_gateway_compresses_large_payloads_without_gzipping_sse():
    nginx = (ROOT / "apps/web-gateway/nginx.conf").read_text(encoding="utf-8")

    for directive in (
        "gzip on;",
        "gzip_vary on;",
        "gzip_proxied any;",
        "gzip_comp_level 5;",
        "gzip_min_length 1024;",
        "application/json",
    ):
        assert directive in nginx
    gzip_types = nginx.split("gzip_types", 1)[1].split(";", 1)[0]
    assert "text/event-stream" not in gzip_types


def test_wts_ls_pool_has_only_prod_credential_input():
    services = yaml.safe_load((ROOT / "docker-compose.yml").read_text())["services"]
    env = services["ls-coordinator"]["environment"]
    assert "LS_PROD_APP" not in env and "LS_PROD_SEC" not in env
    assert env["LS_COORDINATOR_CREDENTIALS_DIR"] == "/run/secrets/ls-coordinator-credentials"
    assert not any(key.startswith("LS_WS_") for key in env)



def _materializer():
    spec = importlib.util.spec_from_file_location(
        "wts_key_files_materializer", ROOT / "scripts/materialize-owner-secret-files.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_owner_secret_fingerprint_tracks_file_metadata_not_values(tmp_path):
    module = _materializer()
    key = tmp_path / "kis-prod-app"
    key.write_text("value-a")
    os.utime(key, ns=(1_000_000_000, 1_000_000_000))
    before = module.secret_fingerprint(tmp_path)
    key.write_text("value-b")  # same size and mtime, different value
    os.utime(key, ns=(1_000_000_000, 1_000_000_000))
    assert module.secret_fingerprint(tmp_path) == before
    os.utime(key, ns=(2_000_000_000, 2_000_000_000))
    assert module.secret_fingerprint(tmp_path) != before


def test_materializer_removes_temp_file_when_replace_fails(tmp_path, monkeypatch):
    module = _materializer()

    def broken_replace(_source, _target):
        raise OSError("injected replace failure")

    monkeypatch.setattr(module.os, "replace", broken_replace)
    try:
        module.atomic_write_secret(tmp_path / "ls-prod-app", "synthetic")
    except OSError as error:
        assert "injected" in str(error)
    else:
        raise AssertionError("replace failure must propagate")
    assert list(tmp_path.iterdir()) == []



def test_materializer_short_write_keeps_existing_file_and_retry_updates(tmp_path, monkeypatch):
    module = _materializer()
    target = tmp_path / "kis-prod-app"
    target.write_text("old-value")
    target.chmod(0o600)
    real_write = os.write
    calls = []

    def short_write(fd, data):
        calls.append(len(data))
        return real_write(fd, bytes(data[:3])) if len(calls) == 1 else 0

    monkeypatch.setattr(module.os, "write", short_write)
    try:
        module.atomic_write_secret(target, "new-value")
    except OSError:
        pass
    assert target.read_text() == "old-value"
    assert sorted(path.name for path in tmp_path.iterdir()) == ["kis-prod-app"]
    monkeypatch.setattr(module.os, "write", real_write)
    assert module.atomic_write_secret(target, "new-value") is True  # retry completes
    assert target.read_text() == "new-value"


def test_materializer_env_inline_comment_and_interpolation(tmp_path):
    script = ROOT / "scripts/materialize-owner-secret-files.py"
    secrets = tmp_path / "secrets"
    (secrets / "core-engine").mkdir(parents=True)
    kept = secrets / "core-engine/kis-prod-sec"
    kept.write_text("old-sec")
    kept.chmod(0o600)
    env_file = tmp_path / ".env"

    def run():
        return subprocess.run([sys.executable, str(script), "--env-file", str(env_file), "--secrets-root",
                               str(secrets)], text=True, capture_output=True, check=False)

    env_file.write_text("KIS_PROD_APP=new-app # memo\nKIS_PROD_SEC= # keep the file\n")
    result = run()
    assert result.returncode == 0, result.stderr
    assert (secrets / "core-engine/kis-prod-app").read_text() == "new-app"
    assert kept.read_text() == "old-sec"

    env_file.write_text("KIS_PROD_APP=new-app\nLS_PROD_APP=${OTHER_KEY}\n")
    result = run()
    assert result.returncode != 0 and "LS_PROD_APP" in result.stderr
    assert not (secrets / "ls-coordinator/credentials/ls-prod-app").exists()



def test_materializer_env_escaped_double_quote_matches_compose(tmp_path):
    env_file = tmp_path / ".env"
    env_file.write_text('REDDIT_USER_AGENT="synthetic \\"client\\"" # memo\n'
                        "KIS_PROD_APP='lit\\\\$x'\n", encoding="utf-8")
    values, interpolated = _materializer().parse_env(env_file)
    assert values["REDDIT_USER_AGENT"] == 'synthetic "client"'
    assert values["KIS_PROD_APP"] == "lit\\\\$x" and not interpolated


_DEPLOY_DOCKER_MOCK = r'''#!/usr/bin/env python3
import csv, json, os, sys
args = sys.argv[1:]
fingerprints = {k: v for k, v in os.environ.items() if k.endswith("_OWNER_SECRET_FINGERPRINT")}
with open(os.environ["MOCK_CALL_LOG"], "a") as log:
    log.write(json.dumps({"args": args, "fingerprints": fingerprints}) + "\n")
revision = os.environ.get("IMAGE_REVISION") or os.environ["MOCK_REVISION"]
rows = list(csv.reader(open(os.environ["MOCK_TSV"]), delimiter="\t"))
if args[0] == "compose":
    tail = args[args.index("docker-compose.yml") + 1:]
    if tail[:1] == ["build"] and os.environ.get("MOCK_EDIT_DURING_BUILD"):
        open(os.environ["MOCK_EDIT_DURING_BUILD"], "a").close()  # source changes while building
    fail_once = os.environ["MOCK_FAIL_WAIT"]
    if tail[:3] == ["up", "-d", "--wait"] and os.path.exists(fail_once):
        os.remove(fail_once)
        sys.exit(1)
    if tail[-3:] == ["config", "--format", "json"]:
        builds = json.loads(os.environ["MOCK_BUILDS"])
        print(json.dumps({"services": {s: {"image": f"local/{o}:t",
                                           "build": {"args": {"VCS_REF": revision}, **builds[s]}}
                                       for s, o, _ in rows}}))
    elif tail[:3] == ["ps", "--all", "--quiet"]:
        print("cid-" + tail[3])
    sys.exit(0)
if args[:2] == ["buildx", "bake"] and "--push" not in args and os.environ.get("MOCK_EDIT_DURING_BUILD"):
    open(os.environ["MOCK_EDIT_DURING_BUILD"], "a").close()  # source changes while baking
if args[:2] == ["image", "inspect"]:
    print("stale-revision" if args[-1] == os.environ.get("MOCK_STALE_IMAGE") else revision)
elif args[0] == "inspect":
    fmt = args[2]
    print("healthy" if "Health" in fmt else "running" if "State.Status" in fmt else revision)
'''


def _git(cwd, *args):
    return subprocess.check_output(["git", "-c", "user.name=contract", "-c", "user.email=contract@example.invalid",
                                    "-c", "commit.gpgsign=false", *args], cwd=cwd, text=True).strip()


def _deploy_harness(tmp_path):
    """docker is a synthetic recorder; the real deploy script and materializer run on fixtures.

    The fixtures are a committed synthetic Git checkout, so the build-input cleanliness gate
    sees only the fixture tree, never the developer's worktree.
    """
    for relative in ("scripts/deploy-compose.sh", "scripts/push-images.sh", "scripts/build-images.sh",
                     "scripts/source-build-images.tsv",
                     "scripts/materialize-owner-secret-files.py", "docker-compose.yml"):
        target = tmp_path / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(ROOT / relative, target)
    # Real build contexts with their real .dockerignore files and the real .gitignore, so the
    # build-input gate judges the same ignore rules as a checkout.
    builds = {}
    for name, service in _load_compose()["services"].items():
        if "build" not in service:
            continue
        context = tmp_path / service["build"]["context"]
        dockerfile = service["build"].get("dockerfile", "Dockerfile")
        builds[name] = {"context": str(context), "dockerfile": dockerfile}
        for relative in (Path(service["build"]["context"]) / ".dockerignore",
                         Path(service["build"]["context"]) / dockerfile):
            if (ROOT / relative).exists():
                (tmp_path / relative).parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(ROOT / relative, tmp_path / relative)
    (tmp_path / ".gitignore").write_text((ROOT / ".gitignore").read_text(encoding="utf-8")
                                         + "\n/bin/\n/calls.jsonl\n/fail-wait-once\n", encoding="utf-8")
    _git(tmp_path, "init", "-q")
    _git(tmp_path, "add", "-A")
    _git(tmp_path, "commit", "-q", "-m", "fixture")
    (tmp_path / ".env").write_text("KIS_PROD_APP=synthetic-app\nKIS_PROD_SEC=synthetic-sec\n"
                                   "LS_PROD_APP=synthetic-ls-app\nLS_PROD_SEC=\n", encoding="utf-8")
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    (bin_dir / "docker").write_text(_DEPLOY_DOCKER_MOCK)
    (bin_dir / "docker").chmod(0o755)
    calls = tmp_path / "calls.jsonl"
    env = os.environ.copy()
    env.update(
        PATH=f"{bin_dir}:{env['PATH']}", MOCK_CALL_LOG=str(calls),
        MOCK_TSV=str(tmp_path / "scripts/source-build-images.tsv"),
        MOCK_BUILDS=json.dumps(builds),
        MOCK_FAIL_WAIT=str(tmp_path / "fail-wait-once"),
        MOCK_REVISION=_git(tmp_path, "rev-parse", "HEAD"),
    )
    for key in ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "IMAGE_REVISION"):
        env.pop(key, None)

    def deploy(*, expect_ok: bool = True) -> dict[str, str]:
        """Run one deploy; return the fingerprints exported to the last compose up."""
        calls.write_text("")
        result = subprocess.run(["bash", str(tmp_path / "scripts/deploy-compose.sh")], cwd=tmp_path,
                                env=env, text=True, capture_output=True, check=False)
        assert (result.returncode == 0) == expect_ok, result.stderr
        assert "synthetic" not in result.stdout + result.stderr
        records = [json.loads(line) for line in calls.read_text().splitlines()]
        assert not any("--force-recreate" in r["args"] for r in records)
        ups = [r for r in records if "up" in r["args"]]
        assert ups and all(r["fingerprints"] == ups[0]["fingerprints"] for r in ups)
        return ups[-1]["fingerprints"]

    deploy.env = env
    return deploy


def test_deploy_passes_value_free_secret_fingerprints_to_plain_compose_up(tmp_path):
    module = _materializer()
    services = _load_compose()["services"]
    for service in module.SERVICE_MAPPINGS:
        label = services[service]["labels"]["mytradingdesk.owner-secret-fingerprint"]
        assert label == "${" + module.fingerprint_variable(service) + ":-unmaterialized}", service
    deploy = _deploy_harness(tmp_path)
    first = deploy()
    assert set(first) == {module.fingerprint_variable(s) for s in module.SERVICE_MAPPINGS}
    secrets = tmp_path / "data/secrets"
    assert (secrets / "core-engine/kis-prod-app").read_text() == "synthetic-app"
    assert not (secrets / "ls-coordinator/credentials/ls-prod-sec").exists()  # empty value: no file
    assert deploy() == first  # unchanged .env: same labels, compose keeps containers

    (tmp_path / ".env").write_text("KIS_PROD_APP=synthetic-app-2\nKIS_PROD_SEC=synthetic-sec\nLS_PROD_APP=\n",
                                   encoding="utf-8")  # rotated KIS key, LS value cleared
    rotated = deploy()
    changed = {name for name in first if first[name] != rotated[name]}
    assert changed == {"API_GATEWAY_OWNER_SECRET_FINGERPRINT", "CORE_ENGINE_OWNER_SECRET_FINGERPRINT"}
    assert (secrets / "ls-coordinator/credentials/ls-prod-app").read_text() == "synthetic-ls-app"


def test_deploy_retry_after_failed_recreate_passes_the_new_fingerprints_again(tmp_path):
    deploy = _deploy_harness(tmp_path)
    first = deploy()
    (tmp_path / ".env").write_text("KIS_PROD_APP=synthetic-app-2\nKIS_PROD_SEC=synthetic-sec\n",
                                   encoding="utf-8")
    (tmp_path / "fail-wait-once").write_text("")  # files replaced, then compose up --wait fails
    attempted = deploy(expect_ok=False)
    assert attempted["CORE_ENGINE_OWNER_SECRET_FINGERPRINT"] != first["CORE_ENGINE_OWNER_SECRET_FINGERPRINT"]
    # Retry: the files already match .env, yet the containers still carry the old label.
    assert deploy() == attempted



def test_deploy_stops_before_compose_when_secrets_root_is_not_writable(tmp_path):
    if os.geteuid() == 0:
        pytest.skip("root ignores directory permissions")
    deploy = _deploy_harness(tmp_path)
    secrets = tmp_path / "data/secrets"
    secrets.mkdir(parents=True)
    secrets.chmod(0o500)
    try:
        result = subprocess.run(["bash", str(tmp_path / "scripts/deploy-compose.sh")], cwd=tmp_path,
                                env=deploy.env, text=True, capture_output=True, check=False)
    finally:
        secrets.chmod(0o700)
    assert result.returncode != 0
    assert "Permission" in result.stderr
    records = [json.loads(line) for line in (tmp_path / "calls.jsonl").read_text().splitlines()]
    assert not any("up" in r["args"] for r in records)


def _run_script(tmp_path, env, script, *args):
    (tmp_path / "calls.jsonl").write_text("")
    result = subprocess.run(["bash", str(tmp_path / "scripts" / script), *args], cwd=tmp_path,
                            env=env, text=True, capture_output=True, check=False)
    records = [json.loads(line)["args"] for line in (tmp_path / "calls.jsonl").read_text().splitlines()]
    return result, records


def _compose_tail(records, verb):
    return [r for r in records if r[0] == "compose" and r[r.index("docker-compose.yml") + 1:][:1] == [verb]]


def test_build_refuses_to_label_uncommitted_build_inputs_with_head(tmp_path):
    # D20: a HEAD label is valid only when every file in a build context that its
    # .dockerignore keeps (plus Dockerfile, ignore file, compose file) matches HEAD.
    deploy = _deploy_harness(tmp_path)
    frontend = tmp_path / "apps/open-trading-api/strategy_builder/frontend"
    # Outside every context's kept set: root note and git-ignored .env are excluded by the root .dockerignore.
    (tmp_path / "review-note.txt").write_text("x")
    (tmp_path / "docs").mkdir()
    (tmp_path / "docs/draft.md").write_text("x")
    ok, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--build-only")
    assert ok.returncode == 0, ok.stderr
    assert len(_compose_tail(records, "build")) == 1 and "images=9" in ok.stdout

    # Excluded by the frontend .dockerignore (**/dist): never reaches the image, so allowed.
    (frontend / "public/dist").mkdir(parents=True)
    (frontend / "public/dist/sw-p10-probe.js").write_text("x")
    ok, _ = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--build-only")
    assert ok.returncode == 0, ok.stderr

    probe = frontend / "coverage/lcov.info"  # git-ignored (coverage/) but kept by the frontend context
    probe.parent.mkdir(parents=True)
    probe.write_text("x")
    assert _git(tmp_path, "check-ignore", str(probe))
    for mode in ("--build-only", None):
        dirty, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", *([mode] if mode else []))
        assert dirty.returncode == 2 and "빌드 입력 1개" in dirty.stderr and "coverage/lcov.info" in dirty.stderr, dirty.stderr
        assert not _compose_tail(records, "build") and not _compose_tail(records, "up")
    probe.unlink()

    (tmp_path / "docker-compose.yml").write_text(  # tracked edit of the build definition
        (tmp_path / "docker-compose.yml").read_text(encoding="utf-8") + "\n", encoding="utf-8")
    dirty, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--build-only")
    assert dirty.returncode == 2 and not _compose_tail(records, "build")
    _git(tmp_path, "checkout", "--", "docker-compose.yml")

    # Race: the tree changes while compose builds; the deploy must stop before any container change.
    env = dict(deploy.env, MOCK_EDIT_DURING_BUILD=str(frontend / "late-edit.ts"))
    raced, records = _run_script(tmp_path, env, "deploy-compose.sh")
    assert raced.returncode == 2 and "빌드 뒤" in raced.stderr
    assert len(_compose_tail(records, "build")) == 1 and not _compose_tail(records, "up")


def test_tokens_keys_and_local_artifacts_are_outside_every_build_context(tmp_path):
    # Credentials and local build/cache output must not be sent by any build context.
    deploy = _deploy_harness(tmp_path)
    ota = "apps/open-trading-api"
    for relative in (f"{ota}/backtester/data/open-trading-api/kis/tokens/KIS20260826",
                     f"{ota}/strategy_builder/data/open-trading-api/kis/tokens/KIS20260617",
                     f"{ota}/api-gateway-go/.kis_token_prod.json", f"{ota}/api-gateway-go/certs/client.key",
                     "apps/tradingagents/.env", "apps/context-service/.env.local",
                     f"{ota}/ls-market-feed/ls-market-feed", f"{ota}/core-engine-rust/target/release/core-engine-rust",
                     "apps/tradingagents/tests/__pycache__/t.cpython-312.pyc",
                     f"{ota}/strategy_builder/frontend/tsconfig.tsbuildinfo",
                     f"{ota}/strategy_builder/frontend/src/run.log"):
        (tmp_path / relative).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / relative).write_text("synthetic")
    result, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--build-only")
    assert result.returncode == 0, result.stderr
    assert len(_compose_tail(records, "build")) == 1


def test_push_with_latest_pushes_version_and_latest_only_for_a_version_tag(tmp_path):
    deploy = _deploy_harness(tmp_path)
    result, records = _run_script(tmp_path, deploy.env, "push-images.sh", "--tag", "v1.2.3", "--with-latest")
    assert result.returncode == 0, result.stderr
    pushes = [r[1] for r in records if r[0] == "push"]
    assert len(pushes) == 18 and sum(image.endswith(":latest") for image in pushes) == 9
    for extra in (("--with-latest",), ("--tag", "latest", "--with-latest"), ("--dev", "--with-latest")):
        result, records = _run_script(tmp_path, deploy.env, "push-images.sh", *extra)
        assert result.returncode == 2 and not [r for r in records if r[0] == "push"], extra


def test_build_images_entrypoint_single_arch_builds_verifies_then_pushes_version_and_latest(tmp_path):
    deploy = _deploy_harness(tmp_path)
    result, records = _run_script(tmp_path, deploy.env, "build-images.sh", "--tag", "v1.2.3", "--with-latest")
    assert result.returncode == 0, result.stderr
    assert [r for r in records if r[0] == "compose" and "build" in r]
    assert len([r for r in records if r[:2] == ["image", "inspect"]]) >= 9
    pushes = [r[1] for r in records if r[0] == "push"]
    assert len(pushes) == 18 and sum(i.endswith(":latest") for i in pushes) == 9
    assert not [r for r in records if r[:2] == ["buildx", "bake"]]


def test_build_images_multi_arch_bakes_without_push_then_checks_inputs_then_pushes(tmp_path):
    deploy = _deploy_harness(tmp_path)
    result, records = _run_script(tmp_path, deploy.env, "build-images.sh", "--multi-arch", "--tag", "v1.2.3")
    assert result.returncode == 0, result.stderr
    bakes = [r for r in records if r[:2] == ["buildx", "bake"]]
    assert len(bakes) == 2 and "--push" not in bakes[0] and "--push" in bakes[1]
    for bake in bakes:  # the resolved (mock: ":t") image reaches every target; no latest without --with-latest
        tags = [a for a in bake if ".tags=" in a]
        assert len(tags) == 9 and all(a.endswith(":t") for a in tags)
    result, records = _run_script(tmp_path, deploy.env, "build-images.sh", "--multi-arch", "--tag", "v1.2.3", "--with-latest")
    assert result.returncode == 0, result.stderr
    assert sum(a.endswith(":latest") for a in [r for r in records if r[:2] == ["buildx", "bake"]][1]) == 9


def test_build_images_multi_arch_publishes_nothing_when_inputs_change_during_bake(tmp_path):
    deploy = _deploy_harness(tmp_path)
    env = dict(deploy.env, MOCK_EDIT_DURING_BUILD=str(tmp_path / "apps/open-trading-api/api-gateway-go/stray.go"))
    result, records = _run_script(tmp_path, env, "build-images.sh", "--multi-arch", "--tag", "v1.2.3")
    assert result.returncode != 0
    bakes = [r for r in records if r[:2] == ["buildx", "bake"]]
    assert len(bakes) == 1 and "--push" not in bakes[0]


def test_push_accepts_the_nine_image_contract_and_pushes_nothing_on_bad_input(tmp_path):
    # D21: the real list mode yields 9 unique images; push must accept them and report the real count.
    deploy = _deploy_harness(tmp_path)
    pushed, records = _run_script(tmp_path, deploy.env, "push-images.sh")
    assert pushed.returncode == 0, pushed.stderr
    pushes = [r for r in records if r[0] == "push"]
    assert len(pushes) == len({r[1] for r in pushes}) == 9
    assert pushed.stdout.strip().endswith("images=9")

    stale = dict(deploy.env, MOCK_STALE_IMAGE=pushes[-1][1])  # only the last image is stale
    result, records = _run_script(tmp_path, stale, "push-images.sh")
    assert result.returncode == 1 and not [r for r in records if r[0] == "push"]

    lister = tmp_path / "scripts/deploy-compose.sh"
    images = "\n".join(r[1] for r in pushes)
    for stub in (f"printf '%s\\n' {shlex.quote(images)} | head -8",          # incomplete list
                 f"printf '%s\\n' {shlex.quote(images)}; exit 3"):            # full list, then failure
        lister.write_text(f"#!/usr/bin/env bash\n{stub}\n")
        result, records = _run_script(tmp_path, deploy.env, "push-images.sh")
        assert result.returncode != 0 and not [r for r in records if r[0] == "push"], stub
