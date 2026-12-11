#!/usr/bin/env python3
"""N18 source inventory and packaging gate (Codx).

Search every tracked/new repository source with an executable extension. Exact
reviewed paths below own the exceptions; discovering a path never approves it.
Library/sample exclusions are not a claim that those paths are protected.
Runtime counter tests, rather than grep, prove that admitted senders run gates.
"""
import hashlib
import json
import re
import os
import subprocess
from pathlib import Path

import yaml

# 저장소 지정 환경 변수는 cwd/-C 를 무시하고 다른 저장소를 읽거나 쓴다 — 판정에 쓰는 git 호출에서 제거한다.
_GIT_REPOSITORY_ENV = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
                       "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX")


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in _GIT_REPOSITORY_ENV}

ROOT = Path(__file__).resolve().parents[1]
BASE = "apps/open-trading-api/"
EXTENSIONS = {".go", ".rs", ".py", ".ts", ".tsx", ".js", ".mjs", ".cjs", ".sh", ".bash"}
SIGNAL = re.compile(r"submit_order\(|submit_cancel\(|submit_raw_post\(|PrepareSupervised|SubmitSupervised|n18_supervised|/stock/order|/api/dostk/ordr|/api/v1/orders|/uapi/domestic-stock/v1/trading/order-")

# Manually reviewed ownership inventory. No directory or glob grants authority.
GROUPS = {
    "protected_runtime": ("Codx: gateway/core/central LS egress", "N18 actual transport and admission boundaries", [
        "core-engine-rust/src/order_api.rs", "core-engine-rust/src/kis_rest.rs",
        "core-engine-rust/src/main.rs", "core-engine-rust/src/watch_bot/evaluation.rs",
        "core-engine-rust/src/watch_bot/gateway.rs",
        "core-engine-rust/src/n18_order_guard.rs", "core-engine-rust/src/n18_supervised.rs",
        "core-engine-rust/src/live_orders.rs",  # Shared live-order consent; no transport.
        "core-engine-rust/src/ls_coordinator.rs",  # Signed read principal; coordinator denies order TRs.
        "core-engine-rust/src/order_execution_window.rs",  # Computes the window consumed by N18 transport.
        "order-guard-go/gate.go",  # Validates policy and wire window at callers' send boundaries.
        "ls-coordinator/egress.go", "ls-coordinator/n18_supervised.go", "ls-coordinator/main.go",
        "api-gateway-go/main.go", "api-gateway-go/handlers/orders.go",
        "api-gateway-go/handlers/kiwoom_domestic.go", "api-gateway-go/handlers/ls_domestic.go",
        "api-gateway-go/handlers/toss_domestic.go", "api-gateway-go/handlers/toss_stop.go", "api-gateway-go/handlers/overseas_broker.go",
        "api-gateway-go/handlers/order_trid.go", "api-gateway-go/handlers/n18_supervised.go",
        "api-gateway-go/handlers/operator_security.go", "api-gateway-go/handlers/health.go",
        "api-gateway-go/kiwoom/client.go", "api-gateway-go/kiwoom/n18_supervised.go",
        "api-gateway-go/ls/n18_supervised.go", "api-gateway-go/toss/client.go",
        "api-gateway-go/toss/n18_identity.go", "api-gateway-go/toss/n18_supervised.go",
        "order-guard-go/wire.go", "order-guard-go/prepared.go", "order-guard-go/draft.go",
        "order-guard-go/supervised.go", "order-guard-go/evidence.go", "order-guard-go/locks.go",
        "api-gateway-go/handlers/order_reconcile_wiring.go",
        "api-gateway-go/handlers/order_reconcile_source.go",  # L2-16: read-only reconcile page reader (GET /api/v1/orders and conditional-orders list reads); no order create/modify/cancel.
    ]),
    "runtime_order_response": ("Codx: core order response", "Order response classification and reconciliation evidence", [
        "core-engine-rust/src/order_response.rs",
    ]),
    "generated_registration": ("Codx: codegen inputs/registry", "Generated registration delegates to guarded proxyPostTR; never edit generated output", [
        "api-gateway-go/handlers/generated_domestic_stock_order.go",
        "api-gateway-go/handlers/generated_domestic_stock_account.go",
    ]),
    "test_fixture": ("Codx: focused regression owners", "Loopback or synthetic command fixtures, not production bypasses", [
        "core-engine-rust/src/n18_order_guard_tests.rs", "core-engine-rust/src/n18_kis_transport_tests.rs",
        "core-engine-rust/src/n18_supervised_tests.rs", "order-guard-go/n18_test.go",
        "order-guard-go/egress_test.go", "order-guard-go/interim_regression_test.go", "order-guard-go/d2_d1_test.go",
        "ls-coordinator/n18_test.go", "ls-coordinator/n18_supervised_test.go",
        "api-gateway-go/ls/client_v2_test.go", "api-gateway-go/ls/n18_supervised_test.go",
        "api-gateway-go/kiwoom/client_test.go", "api-gateway-go/kiwoom/n18_test.go",
        "api-gateway-go/kiwoom/n18_supervised_test.go", "api-gateway-go/kis/client_test.go",
        "api-gateway-go/kis/halt_status_test.go", "api-gateway-go/kis/history_cache_test.go",
        "api-gateway-go/kis/restore_r57_w1_test.go",
        "api-gateway-go/handlers/order_trid_test.go", "api-gateway-go/handlers/unified_orders_test.go", "api-gateway-go/handlers/toss_domestic_test.go", "api-gateway-go/handlers/toss_stop_test.go", "api-gateway-go/handlers/toss_us_stop_test.go",
        "order-guard-go/toss_conditional_test.go",
        "api-gateway-go/handlers/n18_orders_test.go", "api-gateway-go/handlers/n18_supervised_test.go",
        "api-gateway-go/handlers/overseas_broker_test.go", "api-gateway-go/handlers/broker_products_test.go",
        "api-gateway-go/toss/n18_test.go",
        "api-gateway-go/toss/n18_supervised_test.go",
        "api-gateway-go/handlers/degate_fix_test.go",
        "api-gateway-go/toss/krread_test.go", "api-gateway-go/toss/us502_test.go",
        "api-gateway-go/handlers/order_response_evidence_test.go",
        "api-gateway-go/handlers/order_review_fixes_test.go",
        "api-gateway-go/handlers/order_input_internal_test.go",
        "api-gateway-go/handlers/order_input_kis_test.go",
        "api-gateway-go/kis/order_response_regression_test.go",
        "api-gateway-go/kiwoom/order_no_retry_test.go",
        "api-gateway-go/kiwoom/restore_r6_session_end_test.go",
        "api-gateway-go/toss/order_response_regression_test.go",
        "api-gateway-go/toss/restore_r6_session_end_test.go",
        "core-engine-rust/src/restore_r6_kis_session_end_tests.rs",
        "core-engine-rust/src/watch_bot/order_outcome_tests.rs",
        # SW-INT2 F2 review A §5: httptest fake Toss server answering the order-list GET only
        # (tossPending/tossOrderHistory reads); no order create/modify, production code unchanged.
        "api-gateway-go/handlers/domestic_f1_test.go",
        # SW-INT2 F2 review A §5: loopback fake Kiwoom /api/dostk/ordr records cancel/modify bodies;
        # cancelKiwoomOrder runs through the real orderguard.Gate (DefaultPolicy, fixed clock).
        "api-gateway-go/handlers/kiwoom_domestic_sweep_test.go",
        # SW-INT2 F2 review A §5: fake Toss server fails the test on any non-GET ("read-only fixture");
        # overseas order-history paging read only.
        "api-gateway-go/handlers/overseas_broker_orders_test.go",
        # L2-16: httptest fake Toss/KIS/LS read-only reconcile readers; every mock serves list GETs only.
        "api-gateway-go/handlers/order_reconcile_source_test.go",
        # L1 order-response contracts: loopback httptest servers / synthetic vectors only; no real order send path.
        "api-gateway-go/toss/order_token_test.go", "ls-coordinator/egress_test.go",
        "order-guard-go/ls_response_test.go", "order-guard-go/order_response_test.go",
    ]),
    "excluded_library": ("Codx: strategy-builder/backtester", "N18 §3-5 explicitly excludes direct library execution; operational attachment requires new gate intake", [
        "strategy_builder/core/order_executor.py", "strategy_builder/core/data_fetcher.py",
    ]),
    "excluded_sample": ("Codx: vendored KIS examples", "N18 §3-5 explicit direct sample/legacy execution exclusions", [
        "legacy/rest/kis_api.py", "legacy/Sample01/kis_domstk.py",
        "examples_user/domestic_stock/domestic_stock_functions.py",
        "examples_llm/domestic_stock/order_cash/order_cash.py",
        "examples_llm/domestic_stock/order_credit/order_credit.py",
        "examples_llm/domestic_stock/order_rvsecncl/order_rvsecncl.py",
        "examples_llm/domestic_stock/order_resv/order_resv.py",
        "examples_llm/domestic_stock/order_resv_rvsecncl/order_resv_rvsecncl.py",
        "examples_llm/domestic_stock/order_resv_ccnl/order_resv_ccnl.py",
    ]),
}

def main() -> int:
    ownership = {}
    for category, (owner, purpose, paths) in GROUPS.items():
        for path in paths:
            full = BASE + path
            assert full not in ownership and "*" not in full
            ownership[full] = {"category": category, "owner": owner, "purpose": purpose}
    ownership["scripts/check-n18-order-boundaries.py"] = {"category": "architecture_check", "owner": "Codx", "purpose": "This exact-path inventory and repository-wide search"}
    ownership["tests/architecture/order_response_common.py"] = {
        "category": "architecture_check", "owner": "Codx",
        "purpose": "Reads source and fixtures to check shared order response semantics",
    }
    tracked = subprocess.check_output(["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"], cwd=ROOT, env=_git_env()).decode().split("\0")
    found, failures = [], []
    checked = 0
    for relative in sorted(set(tracked)):
        path = ROOT / relative
        if path.suffix not in EXTENSIONS or not path.is_file():
            continue
        checked += 1
        if SIGNAL.search(path.read_text(encoding="utf-8", errors="replace")):
            if relative not in ownership:
                failures.append(f"unreviewed mutation surface: {relative}")
            else:
                found.append({"path": relative, **ownership[relative]})
    policy = ROOT / BASE / "contracts/temporary-order-policy.json"
    revision = hashlib.sha256(policy.read_bytes()).hexdigest()
    for service in ["api-gateway-go", "core-engine-rust", "ls-coordinator"]:
        dockerfile = (ROOT / BASE / service / "Dockerfile").read_text()
        if "COPY contracts/temporary-order-policy.json /app/contracts/temporary-order-policy.json" not in dockerfile:
            failures.append(f"policy missing from {service} runtime image")
    for service in ["api-gateway-go", "ls-coordinator"]:
        if "replace github.com/fentanest/mytradingdesk/order-guard-go => ../order-guard-go" not in (ROOT / BASE / service / "go.mod").read_text():
            failures.append(f"common guard module not bound: {service}")
    compose = yaml.safe_load((ROOT / "docker-compose.yml").read_text())
    services = compose["services"]
    core = services["core-engine"]
    if "ls_coordinator_api_gateway" not in core.get("secrets", []):
        failures.append("core-engine missing purpose-separated N18 internal auth mount")
    if "ls_coordinator_api_gateway" in services["context-service"].get("secrets", []):
        failures.append("N18 auth mount escaped its actual egress owner")
    build = services["ls-coordinator"]["build"]
    if build["context"] != "./apps/open-trading-api" or build["dockerfile"] != "ls-coordinator/Dockerfile":
        failures.append("LS coordinator build context cannot package common module/policy")
    print(json.dumps({"source_files_searched": checked, "policy_revision": revision, "matches": found, "failures": failures}, ensure_ascii=False, indent=2))
    return bool(failures)

if __name__ == "__main__":
    raise SystemExit(main())
