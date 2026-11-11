from __future__ import annotations

from pathlib import Path

import yaml

from .conftest import normalize_source
import ast

ROOT = Path(__file__).resolve().parents[2]


def test_sec_recovery_control_plane_is_secret_authenticated_and_single_worker():
    compose = yaml.safe_load((ROOT / "docker-compose.yml").read_text(encoding="utf-8"))
    service = compose["services"]["context-service"]
    assert service["environment"]["SEC_OPS_AUTH_REQUIRED"] == "true"
    assert service["environment"]["SEC_OPS_TOKEN_FILE"] == "/run/secrets/sec_ops_token"
    assert service["environment"]["SEC_RECOVERY_PROBE_TICKER"] == "${SEC_RECOVERY_PROBE_TICKER:-MSFT}"
    assert service["environment"]["SEC_RECOVERY_FILE_GID"] == "${SEC_RECOVERY_FILE_GID:-1000}"
    assert service["environment"]["SEC_REQUEST_MIN_INTERVAL_SECONDS"] == "${SEC_REQUEST_MIN_INTERVAL_SECONDS:-1.1}"
    assert service["environment"]["SEC_RECOVERY_DIAGNOSTIC_ANCHOR"] == "${SEC_RECOVERY_DIAGNOSTIC_ANCHOR:-}"
    assert service["deploy"]["replicas"] == 1
    assert service["secrets"] == ["sec_ops_token"]
    assert compose["secrets"]["sec_ops_token"]["file"].endswith("sec-ops-token}")

    app_source = (ROOT / "apps/context-service/service/app.py").read_text(encoding="utf-8")
    assert "uvicorn.run(" in app_source
    main = next(node for node in ast.parse(app_source).body
                if isinstance(node, ast.FunctionDef) and node.name == "main")
    assert any(isinstance(node, ast.Call) and ast.unparse(node.func) == "uvicorn.run"
               and any(keyword.arg == "workers" and ast.literal_eval(keyword.value) == 1
                       for keyword in node.keywords)
               for node in ast.walk(main))
    assert normalize_source('"coordination_mode": "single-process"', language="python") in normalize_source(app_source, language="python")
    assert '"/api/ops/sec/recovery-probe"' in app_source
    assert "secrets.compare_digest" in app_source
    assert "confirm_exact_url_browser_success" in app_source
    assert normalize_source('source_maintenance.build(\n                    "financials_diagnostic"', language="python") in normalize_source(app_source, language="python")

    sec_source = (
        ROOT / "apps/context-service/service/providers/adapters/us_sec.py"
    ).read_text(encoding="utf-8")
    assert sec_source.count("recovery_cooldown_override=True") == 1
    assert "browser impersonation is forbidden" in sec_source
    assert '"response_diagnostics"' in sec_source
    assert normalize_source('fcntl.flock(descriptor, fcntl.LOCK_EX)', language="python") in normalize_source(sec_source, language="python")
    assert '"sec-egress-rate-state.json"' in sec_source
    backoff = next(node.value for node in ast.parse(sec_source).body
                   if isinstance(node, ast.Assign)
                   and any(isinstance(target, ast.Name) and target.id == "_SEC_RATE_BACKOFF_SECONDS"
                           for target in node.targets))
    # The one-day value is policy; multiplication layout is not.
    assert all(isinstance(node, (ast.Expression, ast.Constant, ast.BinOp, ast.Mult))
               for node in ast.walk(ast.Expression(backoff)))
    assert eval(compile(ast.Expression(backoff), "<SEC backoff>", "eval"), {"__builtins__": {}}) == 86400


def test_sec_direct_transport_inventory_is_context_adapter_only():
    runtime_roots = [
        ROOT / "apps/context-service/service",
        ROOT / "apps/tradingagents/tradingagents",
    ]
    domain_files = set()
    for runtime_root in runtime_roots:
        for path in runtime_root.rglob("*.py"):
            if "sec.gov" in path.read_text(encoding="utf-8", errors="ignore"):
                domain_files.add(path.relative_to(ROOT).as_posix())
    assert domain_files == {
        "apps/context-service/service/providers/adapters/us_sec.py",
        "apps/tradingagents/tradingagents/dataflows/sec_sources.py",
    }
    disabled = (ROOT / "apps/tradingagents/tradingagents/dataflows/sec_sources.py").read_text(encoding="utf-8")
    assert "raise SecDirectEgressDisabled" in disabled
    assert "requests.get" not in disabled




















def test_context_service_tests_never_write_the_compose_runtime_data_volume():
    conftest = (ROOT / "apps" / "context-service" / "tests" / "conftest.py").read_text(
        encoding="utf-8"
    )

    assert normalize_source('tempfile.mkdtemp(prefix="mytradingdesk-context-tests-")', language="python") in normalize_source(conftest, language="python")
    assert normalize_source('os.environ["CONTEXT_SERVICE_DATA_ROOT"] = _TEST_DATA_ROOT', language="python") in normalize_source(conftest, language="python")
    assert normalize_source('atexit.register(shutil.rmtree, _TEST_DATA_ROOT, ignore_errors=True)', language="python") in normalize_source(conftest, language="python")


def test_context_service_data_root_never_falls_back_to_the_source_tree():
    config_source = (
        ROOT / "apps" / "context-service" / "service" / "config.py"
    ).read_text(encoding="utf-8")
    gitignore = (ROOT / ".gitignore").read_text(encoding="utf-8")

    assert "Path.cwd()" not in config_source
    assert 'parent / "docker-compose.yml"' in config_source
    assert normalize_source('parent / "data" / "context-service"', language="python") in normalize_source(config_source, language="python")
    assert '"./data/context-service"' not in config_source
    assert "apps/context-service/data/context-service/" in gitignore
