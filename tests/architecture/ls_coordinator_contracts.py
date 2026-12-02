from __future__ import annotations

import json
import os
import re
import subprocess
import sys
from pathlib import Path

import yaml

from .broker_direct_call_contracts import repository_files

from .conftest import normalize_source, code_without_comments, parse_entries, braced_body

ROOT = Path(__file__).resolve().parents[2]


def _repository_relative_parts(path: Path) -> tuple[str, ...]:
    """Return only repository-owned path segments, excluding worktree parents."""
    return path.relative_to(ROOT).parts


def _compose() -> dict:
    return yaml.safe_load((ROOT / "docker-compose.yml").read_text(encoding="utf-8"))


def test_all_active_ls_rest_callers_use_v2_and_docker_secret():
    compose = _compose()
    services = compose["services"]
    # Keep the bridge stable while an old host's installed policy is retired.
    assert compose["networks"]["default"]["driver_opts"] == {
        "com.docker.network.bridge.name": "mtd-wts-ls"
    }
    assert (
        "/v1/acquire"
        not in (ROOT / "apps/open-trading-api/ls-coordinator/main.go").read_text()
    )
    assert (
        "/v1/report"
        not in (ROOT / "apps/open-trading-api/ls-coordinator/main.go").read_text()
    )

    caller_secrets = {
        "api-gateway": "ls_coordinator_api_gateway",
        "core-engine": "ls_coordinator_core_engine",
        "ls-market-feed": "ls_coordinator_market_feed",
    }
    for name, secret_name in caller_secrets.items():
        service = services[name]
        assert (
            service["environment"]["LS_COORDINATOR_URL"] == "http://ls-coordinator:2996"
        )
        assert (
            service["environment"]["LS_COORDINATOR_AUTH_SECRET_FILE"]
            == f"/run/secrets/{secret_name}"
        )
        expected_secrets = (
            {secret_name, "ls_coordinator_ingestion", "ls_coordinator_api_gateway"}
            if name == "core-engine"
            else {secret_name}
        )
        assert set(service["secrets"]) == expected_secrets
        if name == "core-engine":
            # N18: only the KIS physical sender receives the existing gateway
            # key for purpose-separated issuer RPC. LS caller identity stays
            # core-engine; removing exact recipient checks was rejected.
            assert service["environment"]["N18_INTERNAL_AUTH_SECRET_FILE"] == (
                "/run/secrets/ls_coordinator_api_gateway"
            )
        assert service["depends_on"]["ls-coordinator"]["condition"] == "service_healthy"


    assert "ls_coordinator_api_gateway" not in services["context-service"].get(
        "secrets", []
    )
    feed = services["ls-market-feed"]
    # Track 12 policy: Compose dependency ordering consumes readiness; process
    # restart policy consumes actual liveness (container exit), not market state.
    assert "/health/ready" in " ".join(feed["healthcheck"]["test"])
    assert "/health/live" not in " ".join(feed["healthcheck"]["test"])
    feed_main = (ROOT / "apps/open-trading-api/ls-market-feed/main.go").read_text()
    assert 'mux.HandleFunc("/health/live"' in feed_main
    assert 'mux.HandleFunc("/health/ready"' in feed_main
    for field in (
        "startup_state",
        "last_error_class",
        "retry_attempt",
        "next_retry_at",
    ):
        assert f'"{field}"' in feed_main
    assert "connectInitialShards" in feed_main
    assert (
        "retryableCoordinatorError"
        in (ROOT / "apps/open-trading-api/ls-market-feed/coordinator.go").read_text()
    )

    auth_map = services["ls-coordinator"]["environment"]["LS_COORDINATOR_AUTH_KEYS"]
    principal_secrets = {
        **caller_secrets,
        "ingestion": "ls_coordinator_ingestion",
        "repair-operator": "ls_coordinator_repair_operator",
    }
    secret_files = {
        "api-gateway": "ls-coordinator-api-gateway.key",
        "core-engine": "ls-coordinator-core-engine.key",
        "ingestion": "ls-coordinator-ingestion.key",
        "ls-market-feed": "ls-coordinator-market-feed.key",
        "repair-operator": "ls-coordinator-repair-operator.key",
    }
    for principal, secret_name in principal_secrets.items():
        assert f"{principal}=/run/secrets/{secret_name}" in auth_map
        assert secret_name in services["ls-coordinator"]["secrets"]
        assert compose["secrets"][secret_name]["file"].endswith(secret_files[principal])

    core = services["core-engine"]
    assert core["environment"]["LS_COORDINATOR_INGESTION_AUTH_SECRET_FILE"] == (
        "/run/secrets/ls_coordinator_ingestion"
    )
    assert "ls_coordinator_ingestion" in core["secrets"]


def test_only_central_egress_receives_ls_rest_credentials():
    services = _compose()["services"]
    egress = services["ls-coordinator"]["environment"]
    # WTS-KEY-FILES: the pair arrives as owner files, never as process env.
    assert "LS_PROD_APP" not in egress and "LS_PROD_SEC" not in egress
    assert egress["LS_COORDINATOR_CREDENTIALS_DIR"] == "/run/secrets/ls-coordinator-credentials"
    mount = "./data/secrets/ls-coordinator/credentials:/run/secrets/ls-coordinator-credentials:ro"
    assert mount in services["ls-coordinator"]["volumes"]
    assert all(mount not in (service.get("volumes") or [])
               for name, service in services.items() if name != "ls-coordinator")
    for name in ("core-engine", "ls-market-feed"):
        env = services[name]["environment"]
        assert env["LS_PROD_APP"] == "", name
        assert env["LS_PROD_SEC"] == "", name
        assert env["LS_PROD_URL"] == "", name
    for name in ("context-service", "tradingagents-web", "tradingagents-cli", "api-gateway"):
        env = services[name]["environment"]
        assert "LS_PROD_APP" not in env, name
        assert "LS_PROD_SEC" not in env, name
        assert "LS_PROD_URL" not in env, name


def test_runtime_secret_gate_checks_active_containers_without_printing_values():
    gate = (ROOT / "scripts/verify-ls-egress-runtime.sh").read_text()
    assert "docker ps -q" in gate
    assert "docker compose config --services" not in gate
    assert "coordinator_id" in gate
    assert 'container_id" = "$coordinator_id"' in gate
    assert "non-egress running container owns LS REST material" in gate
    assert "cannot inspect running container" in gate
    assert 'echo "$app"' not in gate
    assert 'echo "$secret"' not in gate


def test_deployment_tree_has_one_ls_rest_domain_and_credential_owner():
    """확장자별 repo-wide 재귀 gate; generated/vendor/data는 배포 소스가 아니어서 제외한다."""
    extensions = {".go", ".rs", ".py", ".sh", ".yaml", ".yml"}
    excluded_parts = {
        ".git",
        ".worktrees",
        "data",
        "docs",
        "node_modules",
        "target",
        "vendor",
        "examples_llm",
        "examples_user",
        "examples_ws",
    }
    sources = [
        path
        for relative in repository_files()
        for path in [ROOT / relative]
        if path.is_file()
        and path.suffix in extensions
        and not excluded_parts.intersection(_repository_relative_parts(path))
    ]
    rest_domain_owners = set()
    credential_owners = set()
    ws_credential_owners = set()
    for path in sources:
        text = path.read_text(encoding="utf-8", errors="ignore")
        relative = path.relative_to(ROOT).as_posix()
        if "openapi.ls-sec.co.kr:8080" in text:
            rest_domain_owners.add(relative)
        if "LS_PROD_APP" in text or "LS_PROD_SEC" in text:
            credential_owners.add(relative)
        if "LS_WS_APP_" in text or "LS_WS_SEC_" in text:
            ws_credential_owners.add(relative)

    assert rest_domain_owners == {
        "apps/open-trading-api/ls-coordinator/egress.go",
        "tests/architecture/broker_direct_call_contracts.py",  # Literal policy table, not a sender.
        "docker-compose.yml",
        "tests/architecture/ls_coordinator_contracts.py",
    }
    assert credential_owners == {
        "apps/open-trading-api/ls-coordinator/egress.go",
        "apps/open-trading-api/ls-coordinator/egress_test.go",
        "docker-compose.yml",
        "scripts/verify-ls-egress-runtime.sh",
        "scripts/materialize-owner-secret-files.py",  # .env -> coordinator owner files only.
        "tests/architecture/ls_coordinator_contracts.py",
        "tests/architecture/compose_contracts.py",
    }
    # Numbered key literals remain only in rejection tests and empty Compose masks.
    assert ws_credential_owners == {
        "docker-compose.yml",
        "tests/architecture/ls_coordinator_contracts.py",
        "tests/architecture/env_contracts.py",
    }


def test_rust_gateway_feed_and_host_tools_submit_only_logical_v2_requests():
    rust_rest = (
        ROOT / "apps/open-trading-api/core-engine-rust/src/ls_rest.rs"
    ).read_text()
    rust_coord = (
        ROOT / "apps/open-trading-api/core-engine-rust/src/ls_coordinator.rs"
    ).read_text()
    gateway = (
        ROOT / "apps/open-trading-api/api-gateway-go/ls/coordinator.go"
    ).read_text()
    feed = (ROOT / "apps/open-trading-api/ls-market-feed/coordinator.go").read_text()
    host = (ROOT / "scripts/ls_request_coordinator.py").read_text()

    assert "request.send().await" not in rust_rest
    assert "/v2/execute" in rust_coord
    assert '"/v2/execute"' in gateway
    assert '"/v2/execute"' in feed
    assert '"/v2/execute"' in host
    for source in (rust_rest, gateway, feed, host):
        assert "LS_PROD_APP" not in source
        assert "LS_PROD_SEC" not in source


def test_t8412_is_repo_wide_allowlisted_to_w2_closeout_only():
    """신규 KRX-only capability는 확장자별 repo-wide 최소 허용목록으로 잠근다."""
    extensions = {".go", ".rs", ".py", ".sh", ".yaml", ".yml"}
    excluded_parts = {
        ".git",
        ".worktrees",
        "data",
        "docs",
        "node_modules",
        "target",
        "vendor",
        "examples_llm",
        "examples_user",
        "examples_ws",
    }
    owners = {
        path.relative_to(ROOT).as_posix()
        for relative in repository_files()
        for path in [ROOT / relative]
        if path.is_file()
        and path.suffix in extensions
        and not excluded_parts.intersection(_repository_relative_parts(path))
        and "t8412" in path.read_text(encoding="utf-8", errors="ignore")
    }
    assert owners == {
        "apps/open-trading-api/ls-coordinator/coordinator.go",
        "apps/open-trading-api/ls-coordinator/coordinator_test.go",
        "apps/open-trading-api/ls-coordinator/egress.go",
        "apps/open-trading-api/ls-coordinator/egress_test.go",
        "tests/architecture/ls_coordinator_contracts.py",
    }


def test_repair_caller_tr_matrix_and_executable_entrypoints_are_exact():
    egress = (ROOT / "apps/open-trading-api/ls-coordinator/egress.go").read_text()
    egress_code = code_without_comments(egress)
    matrix = re.search(
        r"\bvar\s+repairTRAllowlist\s*=\s*map\s*\[\s*string\s*\]\s*"
        r"map\s*\[\s*string\s*\]\s*struct\s*\{\s*\}\s*\{",
        egress_code,
    )
    assert matrix is not None
    body = braced_body(egress_code, matrix.end() - 1)
    # Full consumption rejects unknown syntax as well as extra callers.
    # Explicit struct{}{} and shorthand {} values are both valid Go.
    value = r'(?:struct\s*\{\s*\}\s*)?\{\s*\}'
    key = r'(?:"[^"\\]+"|`[^`]+`)'
    entry = r'\s*(' + key + r')\s*:\s*' + value + r'\s*(?:,\s*|$)'
    rows = parse_entries(
        body, r'\s*(' + key + r')\s*:\s*\{((?:\s*' + key + r'\s*:\s*'
        + value + r'\s*,?\s*)*)\}\s*(?:,\s*|$)',
    )
    callers = {}
    for caller, inner in rows:
        caller = caller[1:-1]
        assert caller not in callers, "duplicate caller"
        trs = [tr[0][1:-1] for tr in parse_entries(inner, entry)]
        assert len(trs) == len(set(trs)), "duplicate TR"
        callers[caller] = set(trs)
    assert len(rows) == len(callers)
    assert set(callers) == {"repair-f4", "repair-w2"}
    assert callers["repair-f4"] == {"t8452"}
    assert callers["repair-w2"] == {"t8412", "t8452"}
    assert normalize_source('case "ls-socket-probe":') in normalize_source(egress)
    assert "ls-investor-trkey-verify" not in egress
    assert "ls-investor-trkey-verify" not in (ROOT / "apps/open-trading-api/ls-coordinator/ws_sessions.go").read_text()
    assert "LS probe caller may request only /v2/ws-token" in egress
    assert '"us-backfill"' not in egress

    extensions = {".go", ".rs", ".py", ".sh", ".yaml", ".yml"}
    excluded_parts = {
        ".git",
        ".worktrees",
        "data",
        "docs",
        "node_modules",
        "target",
        "vendor",
        "examples_llm",
        "examples_user",
        "examples_ws",
        "tests",
    }
    direct_pattern = re.compile(
        r'(?:Coordinator\(|caller=)"(?:repair-(?:f1|f4|w2|f6)|us-backfill|ls-socket-probe)"'
    )
    owners = {
        path.relative_to(ROOT).as_posix()
        for relative in repository_files()
        for path in [ROOT / relative]
        if path.is_file()
        and path.suffix in extensions
        and not excluded_parts.intersection(_repository_relative_parts(path))
        and direct_pattern.search(path.read_text(encoding="utf-8", errors="ignore"))
    }
    assert owners == {
        "scripts/ls-socket-probe.py",
    }



def test_central_egress_owns_order_safety_readiness_and_wait_metrics():
    egress = (ROOT / "apps/open-trading-api/ls-coordinator/egress.go").read_text()
    coordinator = (
        ROOT / "apps/open-trading-api/ls-coordinator/coordinator.go"
    ).read_text()
    main = (ROOT / "apps/open-trading-api/ls-coordinator/main.go").read_text()
    assert normalize_source('maxAttempts = 1') in normalize_source(egress)
    assert 'Result: "outcome_unknown"' in egress
    assert "restoreUnresolvedOrders" in egress
    assert "send_started" in egress and "send_terminal" in egress
    assert normalize_source('coordinator.Ready()') in normalize_source(egress)
    assert "queue_wait_milliseconds" in coordinator
    assert "broker_wait_milliseconds" in coordinator
    assert "watchdog terminating unhealthy process" in main


def test_ls_numbered_keys_are_masked_or_absent_from_compose():
    services = yaml.safe_load((ROOT / "docker-compose.yml").read_text(encoding="utf-8"))["services"]
    for name, service in services.items():
        env = service.get("environment") or {}
        assert all(value == "" for key, value in env.items() if key.startswith("LS_WS_")), name


def test_obsolete_numbered_credentials_are_masked_after_env_file_merge(tmp_path):
    """P2A-R1: a stale synthetic env_file must not inject its 12 credentials."""
    services = _compose()["services"]
    keys = [f"{broker}_WS_{field}_{slot}"
            for broker in ("LS", "KIS")
            for field in ("APP", "SEC") for slot in range(1, 4)]
    env_file = tmp_path / ".env"
    env_file.write_text("".join(f"{key}=obsolete-synthetic-{key}\n" for key in keys))
    # Extract the actual env_file/override boundary; config never starts a container.
    boundary = {}
    for name, service in services.items():
        if service.get("env_file"):
            assert service["env_file"] == [".env"], name
            boundary[name] = {
                "image": "synthetic-env-boundary",
                "env_file": service["env_file"],
                "environment": {key: value for key, value in service.get("environment", {}).items()
                                if key in keys},
            }
    assert "core-engine" in boundary
    compose_file = tmp_path / "compose.yml"
    compose_file.write_text(yaml.safe_dump({"services": boundary}))
    result = subprocess.run(
        ["docker", "compose", "--project-name", "p2a-fix1-env-regression",
         "--env-file", str(env_file), "-f", str(compose_file), "config", "--format", "json"],
        cwd=tmp_path, env={"PATH": os.environ["PATH"]},
        capture_output=True, text=True, check=False,
    )
    assert result.returncode == 0, result.stderr
    resolved = json.loads(result.stdout)["services"]
    for name in boundary:
        effective = resolved[name]["environment"]
        assert all(effective.get(key, "") == "" for key in keys), name


def test_kis_single_realtime_key_reaches_only_feed():
    """The single PROD pair reaches the feed through its approval-only aliases."""
    services = yaml.safe_load((ROOT / "docker-compose.yml").read_text(encoding="utf-8"))["services"]
    for name, service in services.items():
        env = service.get("environment") or {}
        assert all(value == "" for key, value in env.items() if key.startswith("KIS_WS_")), name
    feed = services["ls-market-feed"]["environment"]
    assert feed["KIS_ORDER_APP"] == "${KIS_PROD_APP:-}"
    assert feed["KIS_ORDER_SEC"] == "${KIS_PROD_SEC:-}"
    assert "KIS_PROD_SEC" not in feed and "KIS_PROD_APP" not in feed
    for name, service in services.items():
        if name != "ls-market-feed":
            env = service.get("environment") or {}
            assert "KIS_ORDER_SEC" not in env or env["KIS_ORDER_SEC"] == "", name
    feed_dir = ROOT / "apps/open-trading-api/ls-market-feed"
    source = (feed_dir / "kis_ws.go").read_text(encoding="utf-8")
    assert 'os.Getenv("KIS_ORDER_APP")' in source and 'os.Getenv("KIS_ORDER_SEC")' in source
    # 주문 키 값은 approval 발급(kisApprovals)으로만 흐른다. F2 통보 컬럼의
    # ACNT_NO/ACNT_NAME(kis_ws.go: KIS 복호화)와 LS SC1/AS1 원문 body는
    # 수신 전용이다. 아래 금지는 주문 REST 경로와 CANO/ACNT_PRDT_CD 주문
    # 요청 필드에 한정한다. 현재 통보 컬럼은 그 금지 문자열과 충돌하지 않는다.
    for path in feed_dir.glob("*.go"):
        if path.name.endswith("_test.go"):
            continue
        text = path.read_text(encoding="utf-8")
        for forbidden in ("/uapi/domestic-stock/v1/trading", "/uapi/overseas-stock/v1/trading", "CANO", "ACNT_PRDT_CD"):
            assert forbidden not in text, (path.name, forbidden)
    assert "kisMaxKeys" not in source
    assert "KIS_WS_" not in source
