"""One-shot validation, warning baseline, and generated-drift wiring.

Track 9 generated outputs must use an exact file allowlist and zero diff. A
warning-style baseline was rejected because generated drift has no accepted
nonzero state. Track D archived nine completed repair regressions, so the live
shell-test boundary is exactly three files.
"""

from __future__ import annotations

from collections import Counter
import json
import os
import subprocess
import sys
from pathlib import Path

from .conftest import normalize_source
import ast
import shlex

ROOT = Path(__file__).resolve().parents[2]


def test_broker_api_spec_index_accepts_current_evidence_set() -> None:
    result = subprocess.run(
        [sys.executable, "scripts/verify-api-spec-index.py", "--check"],
        cwd=ROOT,
        capture_output=True,
        text=True,
        check=False,
    )
    assert result.returncode == 0, result.stdout + result.stderr


def test_warning_manifest_pins_tools_packages_codes_and_counts() -> None:
    manifest = json.loads(
        (ROOT / "scripts/validation-warning-baseline.json").read_text(encoding="utf-8")
    )
    assert manifest["schema_version"] == 1
    baselines = {
        entry["tool"]: entry
        for entry in manifest["baselines"]
        if entry["tool"] != "ruff-upi"
    }
    assert set(baselines) == {"cargo-clippy", "ruff"}
    ruff_upi = {
        entry["package"]: entry
        for entry in manifest["baselines"]
        if entry["tool"] == "ruff-upi"
    }
    assert set(ruff_upi) == {
        "apps/context-service",
        "apps/open-trading-api",
        "apps/tradingagents",
    }
    for entry in ruff_upi.values():
        assert entry["select"] == ["UP", "I"]
        assert entry["captured_at_head"]
        assert entry["violation_count"] == sum(entry["violations"].values())
        assert all(key.count("|") == 2 for key in entry["violations"])
    assert baselines["cargo-clippy"]["package"] == (
        "apps/open-trading-api/core-engine-rust"
    )
    assert baselines["cargo-clippy"]["dead_code_allowlist"] == (
        "clippy-dead-code-allowlist.json"
    )
    clippy_counts = baselines["cargo-clippy"]["warning_counts"]
    assert sum(clippy_counts.values()) == 181
    assert "dead_code" not in clippy_counts
    assert "unused_imports" not in clippy_counts
    assert baselines["ruff"]["package"] == "apps/tradingagents"
    assert baselines["ruff"]["warning_counts"] == {}
    for entry in baselines.values():
        assert entry["version"]
        assert all(
            isinstance(code, str)
            and code
            and isinstance(count, int)
            and count >= 0
            for code, count in entry["warning_counts"].items()
        )

    allowlist = json.loads(
        (ROOT / "scripts/clippy-dead-code-allowlist.json").read_text(encoding="utf-8")
    )
    assert allowlist["schema_version"] == 1
    entries = allowlist["entries"]
    # WF-1 now consumes HotCommit generation/digest; its stale allowance is removed.
    assert len(entries) == 9
    assert not any(
        entry["file"] == "src/series_ledger_store/writer.rs"
        and entry["symbol"] == "metadata_generation, projection_digest"
        for entry in entries
    )
    assert Counter(entry["owner"] for entry in entries) == {'W-N18S': 7, 'N17': 1, 'W-F4': 1}
    assert all(entry["code"] == "dead_code" for entry in entries)
    assert all(
        not any(char in entry[field] for char in "*?[")
        for entry in entries
        for field in ("file", "symbol")
    )


def test_warning_checker_rejects_a_new_or_increased_code(tmp_path: Path) -> None:
    manifest = {
        "schema_version": 1,
        "baselines": [
            {
                "tool": "ruff",
                "version": "fixture",
                "package": "fixture-package",
                "warning_counts": {"F401": 1},
            }
        ],
    }
    manifest_path = tmp_path / "baseline.json"
    diagnostics_path = tmp_path / "ruff.json"
    manifest_path.write_text(json.dumps(manifest), encoding="utf-8")
    checker = ROOT / "scripts/check-validation-warning-baseline.py"

    diagnostics_path.write_text(json.dumps([{"code": "F401"}]), encoding="utf-8")
    same = subprocess.run(
        [
            os.fspath(checker),
            "--manifest",
            os.fspath(manifest_path),
            "--tool",
            "ruff",
            "--input",
            os.fspath(diagnostics_path),
        ],
        text=True,
        capture_output=True,
        check=False,
    )
    assert same.returncode == 0

    diagnostics_path.write_text(
        json.dumps([{"code": "F401"}, {"code": "B006"}]), encoding="utf-8"
    )
    increased = subprocess.run(
        [
            os.fspath(checker),
            "--manifest",
            os.fspath(manifest_path),
            "--tool",
            "ruff",
            "--input",
            os.fspath(diagnostics_path),
        ],
        text=True,
        capture_output=True,
        check=False,
    )
    assert increased.returncode == 1
    assert "B006 actual=1 allowed=0" in increased.stdout


def test_warning_checker_deduplicates_same_cargo_diagnostic_across_targets(
    tmp_path: Path,
) -> None:
    manifest = {
        "schema_version": 1,
        "baselines": [
            {
                "tool": "cargo-clippy",
                "version": "fixture",
                "package": "fixture-package",
                "warning_counts": {"dead_code": 2},
            }
        ],
    }
    manifest_path = tmp_path / "baseline.json"
    diagnostics_path = tmp_path / "cargo.jsonl"
    manifest_path.write_text(json.dumps(manifest), encoding="utf-8")
    checker = ROOT / "scripts/check-validation-warning-baseline.py"

    def warning(target: str, line: int) -> dict[str, object]:
        return {
            "reason": "compiler-message",
            "target": {"name": target},
            "message": {
                "level": "warning",
                "message": "function is never used",
                "code": {"code": "dead_code"},
                "spans": [
                    {
                        "file_name": "src/main.rs",
                        "line_start": line,
                        "line_end": line,
                        "column_start": 1,
                        "column_end": 8,
                        "is_primary": True,
                    }
                ],
            },
        }

    diagnostics_path.write_text(
        "\n".join(
            json.dumps(item)
            for item in (
                warning("main", 10),
                warning("secondary-bin", 10),
                warning("main", 20),
            )
        ),
        encoding="utf-8",
    )
    result = subprocess.run(
        [
            os.fspath(checker),
            "--manifest",
            os.fspath(manifest_path),
            "--tool",
            "cargo-clippy",
            "--input",
            os.fspath(diagnostics_path),
        ],
        text=True,
        capture_output=True,
        check=False,
    )
    assert result.returncode == 0
    assert "dead_code: 2/2" in result.stdout


def _dead_code_warning(symbol: str, line: int) -> dict[str, object]:
    return {
        "reason": "compiler-message",
        "message": {
            "level": "warning",
            "message": f"function `{symbol}` is never used",
            "code": {"code": "dead_code"},
            "spans": [
                {
                    "file_name": "src/fixture.rs",
                    "line_start": line,
                    "line_end": line,
                    "column_start": 1,
                    "column_end": len(symbol) + 1,
                    "is_primary": True,
                }
            ],
        },
    }


def _write_dead_code_fixture(
    tmp_path: Path, diagnostics: list[dict[str, object]], allow_symbols: list[str]
) -> tuple[Path, Path]:
    allowlist_path = tmp_path / "allowlist.json"
    allowlist_path.write_text(
        json.dumps(
            {
                "schema_version": 1,
                "entries": [
                    {
                        "file": "src/fixture.rs",
                        "symbol": symbol,
                        "code": "dead_code",
                        "owner": "fixture-owner",
                        "purpose": "fixture purpose",
                        "release_condition": "fixture release condition",
                    }
                    for symbol in allow_symbols
                ],
            }
        ),
        encoding="utf-8",
    )
    manifest_path = tmp_path / "baseline.json"
    manifest_path.write_text(
        json.dumps(
            {
                "schema_version": 1,
                "baselines": [
                    {
                        "tool": "cargo-clippy",
                        "version": "fixture",
                        "package": "fixture-package",
                        "dead_code_allowlist": allowlist_path.name,
                        "warning_counts": {},
                    }
                ],
            }
        ),
        encoding="utf-8",
    )
    diagnostics_path = tmp_path / "cargo.jsonl"
    diagnostics_path.write_text(
        "\n".join(json.dumps(diagnostic) for diagnostic in diagnostics),
        encoding="utf-8",
    )
    return manifest_path, diagnostics_path


def _run_warning_checker(
    manifest_path: Path, diagnostics_path: Path
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [
            os.fspath(ROOT / "scripts/check-validation-warning-baseline.py"),
            "--manifest",
            os.fspath(manifest_path),
            "--tool",
            "cargo-clippy",
            "--input",
            os.fspath(diagnostics_path),
        ],
        text=True,
        capture_output=True,
        check=False,
    )


def test_warning_checker_rejects_dead_code_outside_exact_allowlist(
    tmp_path: Path,
) -> None:
    manifest_path, diagnostics_path = _write_dead_code_fixture(
        tmp_path,
        [_dead_code_warning("allowed", 10), _dead_code_warning("injected", 20)],
        ["allowed"],
    )

    result = _run_warning_checker(manifest_path, diagnostics_path)

    assert result.returncode == 1
    assert "dead_code allowlist exact matches: 1" in result.stdout
    assert "dead_code: 1/0" in result.stdout
    assert "증가: dead_code actual=1 allowed=0" in result.stdout


def test_warning_checker_rejects_stale_dead_code_allowlist(tmp_path: Path) -> None:
    manifest_path, diagnostics_path = _write_dead_code_fixture(
        tmp_path, [{"reason": "build-finished", "success": True}], ["removed_symbol"]
    )

    result = _run_warning_checker(manifest_path, diagnostics_path)

    assert result.returncode == 1
    assert "dead_code allowlist exact matches: 0" in result.stdout
    assert "stale dead_code allowlist entries:" in result.stdout
    assert "dead_code src/fixture.rs::removed_symbol" in result.stdout


def test_warning_checker_accepts_exact_dead_code_allowlist(tmp_path: Path) -> None:
    manifest_path, diagnostics_path = _write_dead_code_fixture(
        tmp_path, [_dead_code_warning("allowed", 10)], ["allowed"]
    )

    result = _run_warning_checker(manifest_path, diagnostics_path)

    assert result.returncode == 0
    assert "dead_code allowlist exact matches: 1" in result.stdout
    assert "신규·증가 경고 0" in result.stdout


def test_warning_checker_matches_same_named_dead_code_by_allowlist_multiplicity(
    tmp_path: Path,
) -> None:
    diagnostics = [_dead_code_warning("allocation", line) for line in (97, 353)]
    for diagnostic in diagnostics:
        diagnostic["message"]["message"] = "field `allocation` is never read"
    manifest_path, diagnostics_path = _write_dead_code_fixture(
        tmp_path, diagnostics, ["allocation", "allocation"]
    )

    both = _run_warning_checker(manifest_path, diagnostics_path)
    assert both.returncode == 0, both.stdout + both.stderr
    assert "신규·증가 경고 0" in both.stdout

    manifest_path, diagnostics_path = _write_dead_code_fixture(
        tmp_path, diagnostics, ["allocation"]
    )
    one = _run_warning_checker(manifest_path, diagnostics_path)
    assert one.returncode == 1, one.stdout + one.stderr
    assert "dead_code: 1/0" in one.stdout


def test_warning_checker_rejects_same_key_dead_code_multiplicity_increase(
    tmp_path: Path,
) -> None:
    diagnostics = [_dead_code_warning("allocation", line) for line in (97, 353, 9999)]
    for diagnostic in diagnostics:
        diagnostic["message"]["message"] = "field `allocation` is never read"
    manifest_path, diagnostics_path = _write_dead_code_fixture(
        tmp_path, diagnostics, ["allocation", "allocation"]
    )

    result = _run_warning_checker(manifest_path, diagnostics_path)
    assert result.returncode == 1, result.stdout + result.stderr
    assert "dead_code: 1/0" in result.stdout


def test_validate_all_keeps_explicit_language_boundaries() -> None:
    source = (ROOT / "scripts/validate-all.sh").read_text(encoding="utf-8")
    assert "scripts/verify-repository-contracts.sh" in source
    assert "scripts/verify-api-spec-index.py" in source
    assert "scripts/verify-context-api-index.py" in source
    assert "scripts/check-generated-drift.py" in source
    matrix_calls = [shlex.split(line.rstrip("\\"), comments=True)
                    for line in source.splitlines() if "scripts/tz-matrix-test.sh" in line]
    assert any(call[-2:] == ["all", "--strict"] for call in matrix_calls)
    # D22: baseline is a validation mode too; the diagnostic default exits 0 on
    # uniform/flaky/skip results and must not reach "모든 검증 통과".
    assert len(matrix_calls) == 2
    assert all(call[-1] == "--strict" for call in matrix_calls)
    assert 'scripts/tests/upstream-merge-scaffold.test.sh' in source
    assert 'scripts/test-wts-startup.py' in source
    assert 'scripts/test-core-startup-recovery.py' not in source
    assert 'scripts/scan-candle-integrity.py' not in source
    for module in (
        "apps/open-trading-api/api-gateway-go",
        "apps/open-trading-api/ls-coordinator",
        "apps/open-trading-api/ls-market-feed",
    ):
        assert module in source
    for package in (
        "apps/open-trading-api/frontend-shared",
        "apps/open-trading-api/strategy_builder/frontend",
        "tests/e2e",
    ):
        assert package in source
    assert "apps/tradingagents" in source
    assert "npm run test" in source

    broker_index_source = (ROOT / "scripts/verify-api-spec-index.py").read_text(
        encoding="utf-8"
    )
    assert "EXPECTED_FILES = frozenset(" in broker_index_source
    assert normalize_source('CLASSIFIED_FILES = {', language="python") in normalize_source(broker_index_source, language="python")
    assert 'BROKER_ROOT.glob("*.md")' in broker_index_source
    assert "verify-context-api-index.py" in broker_index_source

    context_index_source = (ROOT / "scripts/verify-context-api-index.py").read_text(
        encoding="utf-8"
    )
    assert "EXPECTED_ROUTES = (" in context_index_source
    assert "ast.parse(" in context_index_source
    assert "service/app.py" in context_index_source
    assert "verify-api-spec-index.py" in context_index_source

    matrix_source = (ROOT / "scripts/tz-matrix-test.sh").read_text(encoding="utf-8")
    for outcome in ("fail", "flaky", "uniform", "skip"):
        assert f"[ ${outcome} -ne 0 ]" in matrix_source
    assert "context-full" in matrix_source
    assert "agents-full" in matrix_source


def test_generated_drift_gate_pins_outputs_and_deleted_openapi_policy() -> None:
    source = (ROOT / "scripts/check-generated-drift.py").read_text(encoding="utf-8")
    makefile = (ROOT / "apps/open-trading-api/Makefile").read_text(encoding="utf-8")

    assert "EXPECTED_GENERATED_PATHS = (" in source
    assert any(ast.unparse(node.func) == "run"
               and [ast.literal_eval(value) for value in node.args[1:5]] == ["git", "diff", "--exit-code", "--"]
               for node in ast.walk(ast.parse(source))
               if isinstance(node, ast.Call) and len(node.args) >= 5
               and all(isinstance(value, ast.Constant) for value in node.args[1:5]))
    assert "apps/open-trading-api/tr_registry.json" in source
    assert "generated_domestic_stock_quote.go" in source
    assert "core-engine-rust/src/ws_generated.rs" in source
    assert "strategy_builder/frontend/src/lib/api/generated/base.ts" in source
    assert "strategy_builder/frontend/src/generated/frontend-shared/api/client-core.ts" in source
    assert "domestic-session-contract.json" in source
    assert "us-session-contract.json" in source
    assert "ls-market-event-contract.json" in source
    assert ".pytest_cache/phase2-openapi.yaml" not in source
    assert 'cache_dir / "phase2-openapi.yaml"' in source
    assert normalize_source('OPEN_API_ROOT / "docs/openapi.yaml"', language="python") in normalize_source(source, language="python")
    assert "check-generated-drift:" in makefile


def test_registry_overrides_own_preexisting_generated_handler_corrections() -> None:
    registry = json.loads(
        (ROOT / "apps/open-trading-api/tr_registry.json").read_text(encoding="utf-8")
    )["entries"]

    domestic_params = {
        item["name"]: item
        for item in registry["domestic_stock.investor_trade_by_stock_daily"]["params"]
    }
    assert domestic_params["FID_ORG_ADJ_PRC"]["required"] is False
    assert domestic_params["FID_ETC_CLS_CODE"]["required"] is False

    overseas_nccs = registry["overseas_stock.inquire_nccs"]
    assert overseas_nccs["tr_id"]["paper"] == "VTTS3018R"
    nccs_params = {item["name"]: item for item in overseas_nccs["params"]}
    assert nccs_params["CTX_AREA_FK200"]["required"] is False
    assert nccs_params["CTX_AREA_NK200"]["required"] is False

    builder_source = (
        ROOT / "apps/open-trading-api/tools/build_tr_registry.py"
    ).read_text(encoding="utf-8")
    assert normalize_source('override_fields.pop("param_overrides", {})', language="python") in normalize_source(builder_source, language="python")
    assert "param_overrides references unknown params" in builder_source


def test_tz_matrix_strict_rejects_uniform_failure_without_changing_default(
    tmp_path: Path,
) -> None:
    fake_root = tmp_path / "repo"
    (fake_root / "apps/open-trading-api/ls-market-feed").mkdir(parents=True)
    fake_bin = tmp_path / "bin"
    fake_bin.mkdir()
    fake_go = fake_bin / "go"
    fake_go.write_text(
        "#!/usr/bin/env bash\necho 'fixture failure'\nexit 1\n",
        encoding="utf-8",
    )
    fake_go.chmod(0o755)
    env = os.environ.copy()
    env["TZ_MATRIX_ROOT"] = os.fspath(fake_root)
    env["PATH"] = f"{fake_bin}:{env['PATH']}"
    env["REDIS_TEST_URL"] = "redis://127.0.0.1:6416/15"  # fake go never connects
    script = ROOT / "scripts/tz-matrix-test.sh"

    default = subprocess.run(
        ["bash", os.fspath(script), "feed"],
        cwd=ROOT,
        env=env,
        text=True,
        capture_output=True,
        check=False,
    )
    strict = subprocess.run(
        ["bash", os.fspath(script), "feed", "--strict"],
        cwd=ROOT,
        env=env,
        text=True,
        capture_output=True,
        check=False,
    )
    assert default.returncode == 0
    assert "똑같이 실패" in default.stdout
    assert strict.returncode == 1
    assert "strict 판정" in strict.stdout


def _run_tz_matrix(
    tmp_path: Path, tool: str, body: str, suite: str, *args: str,
    extra_env: dict[str, str] | None = None,
) -> subprocess.CompletedProcess[str]:
    """Run the real matrix judge over a synthetic runner (no real suites)."""
    fake_root = tmp_path / "repo"
    for app in ("open-trading-api/ls-market-feed", "open-trading-api/core-engine-rust",
                "open-trading-api/strategy_builder/frontend", "context-service"):
        (fake_root / "apps" / app).mkdir(parents=True, exist_ok=True)
    fake_bin = tmp_path / "bin"
    fake_bin.mkdir(exist_ok=True)
    runner = fake_bin / tool
    runner.write_text("#!/usr/bin/env bash\n" + body, encoding="utf-8")
    runner.chmod(0o755)
    env = os.environ.copy()
    env["TZ_MATRIX_ROOT"] = os.fspath(fake_root)
    env["TZ_MATRIX_GO_CACHE"] = os.fspath(tmp_path / "gocache")
    env["COUNTER"] = os.fspath(tmp_path / "count")
    env["REDIS_TEST_URL"] = "redis://127.0.0.1:6416/15"  # fake runners never connect
    env["PATH"] = f"{fake_bin}:{env['PATH']}"
    env.update(extra_env or {})
    return subprocess.run(
        ["bash", os.fspath(ROOT / "scripts/tz-matrix-test.sh"), suite, *args],
        cwd=ROOT, env=env, text=True, capture_output=True, check=False,
    )


def test_tz_matrix_same_go_failure_with_different_timings_is_uniform(
    tmp_path: Path,
) -> None:
    # 2026-10-20 실측 형태: 같은 F2 fixture 실패가 네 존에서 반복되고 소요 시간만 다르다.
    body = (
        'n=$(( $(cat "$COUNTER" 2>/dev/null || echo 0) + 1 )); echo $n > "$COUNTER"\n'
        "printf -- '--- FAIL: TestF2Fixture (0.0%ds)\\n    --- FAIL: TestF2Fixture/redis (0.0%ds)\\n"
        "FAIL\\nFAIL\\tgithub.com/x/feed\\t18.%ds\\nFAIL\\n' $n $n $n\nexit 1\n"
    )
    result = _run_tz_matrix(tmp_path, "go", body, "feed", "--strict")
    assert result.returncode == 1, result.stdout
    assert "실행된 4개 존(4개 중)에서 **똑같이** 실패" in result.stdout
    assert "시간대 결함" not in result.stdout.replace("시간대 결함은 아니지만", "")
    assert "대조군(같은 존 재실행)이 첫 실행과 달랐다" not in result.stdout

    # unittest 실패 이름에는 공백이 있다 — 서명을 단어 단위로 쪼개 비교하면 같은 실패도 갈린다.
    unittest_body = (
        "printf 'FAIL: test_kst_day (tests.test_kst_clock_contract.T.test_kst_day)\\n"
        "Ran 3 tests in 0.0%ds\\n\\nFAILED (failures=1)\\n' $RANDOM >&2\nexit 1\n"
    )
    unittest_result = _run_tz_matrix(tmp_path / "unittest", "python3", unittest_body, "context")
    assert "똑같이** 실패" in unittest_result.stdout, unittest_result.stdout
    assert "시간대 결함이다" not in unittest_result.stdout


def test_tz_matrix_partial_not_run_reports_actual_zone_count(tmp_path: Path) -> None:
    body = (
        'if [ "$TZ" = Pacific/Kiritimati ]; then echo "go: command not found"; exit 127; fi\n'
        "printf -- '--- FAIL: TestF2Fixture (0.00s)\\nFAIL\\n'; exit 1\n"
    )
    result = _run_tz_matrix(tmp_path, "go", body, "feed", "--strict")
    assert result.returncode == 1, result.stdout
    assert "실행된 3개 존(4개 중)에서 **똑같이** 실패" in result.stdout
    assert "미실행·0건 존(Pacific/Kiritimati)은 검사 안 됨" in result.stdout
    assert "네 존" not in result.stdout  # 존별·마지막 요약 모두 실행 존 기준


def test_tz_matrix_container_source_snapshot_follows_tmpdir(tmp_path: Path) -> None:
    tmpdir = tmp_path / "tmpdir"
    tmpdir.mkdir()
    body = 'printf "%s\\n" "$@" >> "$COUNTER.args"; echo "3 passed in 0.1s"\n'
    result = _run_tz_matrix(
        tmp_path, "docker", body, "context-full", extra_env={"TMPDIR": os.fspath(tmpdir)}
    )
    assert result.returncode == 0, result.stdout
    args = (tmp_path / "count.args").read_text(encoding="utf-8").splitlines()
    mounts = [args[i + 1] for i, arg in enumerate(args) if arg == "-v"]
    assert len(mounts) == 5
    assert all(m.startswith(f"{tmpdir}/mytradingdesk-tz-source.") for m in mounts), mounts


def test_tz_matrix_keeps_full_pytest_parameter_ids(tmp_path: Path) -> None:
    # 실제 pytest -q 요약 형식. 파라미터에 공백이 있다.
    differ = (
        'case "$TZ" in UTC|Asia/Seoul) p="same first" ;; *) p="same second" ;; esac\n'
        'echo "FAILED tests/test_p.py::test_case[$p] - AssertionError: assert \'$p\'..."\n'
        'echo "1 failed, 3 passed in 0.0${RANDOM}s"; exit 1\n'
    )
    env = {"TMPDIR": os.fspath(tmp_path)}
    result = _run_tz_matrix(tmp_path / "differ", "docker", differ, "context-full", extra_env=env)
    assert result.returncode == 1, result.stdout
    assert "시간대 결함이다" in result.stdout

    same = differ.replace('p="same second"', 'p="same first"')
    control = _run_tz_matrix(tmp_path / "same", "docker", same, "context-full", extra_env=env)
    assert control.returncode == 0, control.stdout
    assert "똑같이** 실패" in control.stdout


def test_tz_matrix_node_tap_skip_only_is_not_a_pass(tmp_path: Path) -> None:
    # 실제 node --test(비TTY TAP) 출력: skip 1건·todo 1건, 통과 0건, exit 0.
    skipped = (
        "printf 'TAP version 13\\nok 1 - sample skip # SKIP\\nnot ok 2 - sample todo # TODO\\n"
        "1..2\\n# tests 2\\n# pass 0\\n# fail 0\\n# skipped 1\\n# todo 1\\n'\n"
    )
    result = _run_tz_matrix(tmp_path / "skip", "node", skipped, "n13-u9", "--strict")
    assert result.returncode == 1, result.stdout
    assert "0건 실행" in result.stdout
    assert "계약 유지" not in result.stdout

    passing = "printf 'TAP version 13\\nok 1 - sample\\n1..1\\n# tests 1\\n# pass 1\\n# fail 0\\n'\n"
    control = _run_tz_matrix(tmp_path / "pass", "node", passing, "n13-u9", "--strict")
    assert control.returncode == 0, control.stdout

    # 같은 유형: unittest 가 전부 건너뛰면 `Ran 2 tests` 가 있어도 실행 0건이다.
    unittest_skip = "printf 'Ran 2 tests in 0.000s\\n\\nOK (skipped=2)\\n' >&2\n"
    ut = _run_tz_matrix(tmp_path / "ut", "python3", unittest_skip, "context", "--strict")
    assert ut.returncode == 1, ut.stdout
    assert "0건 실행" in ut.stdout


def test_tz_matrix_strict_go_suite_without_redis_test_env_is_not_run(tmp_path: Path) -> None:
    body = (
        "printf -- '--- PASS: TestUnit (0.00s)\\n--- SKIP: TestRedisReplay (0.00s)\\n"
        "PASS\\nok  \\tgithub.com/x/feed\\t0.02s\\n'\n"
    )
    missing = _run_tz_matrix(
        tmp_path / "missing", "go", body, "feed", "--strict", extra_env={"REDIS_TEST_URL": ""}
    )
    assert missing.returncode == 1, missing.stdout
    assert "미실행 — Redis 시험 환경 없음" in missing.stdout
    assert "계약 유지" not in missing.stdout

    present = _run_tz_matrix(tmp_path / "present", "go", body, "feed", "--strict")
    assert present.returncode == 0, present.stdout
    assert "✅ 통과 · 건너뜀 1" in present.stdout


def test_tz_matrix_distinguishes_different_rust_failures_by_zone(tmp_path: Path) -> None:
    body = (
        'case "$TZ" in UTC|Asia/Seoul) name=ledger::a ;; *) name=ledger::b ;; esac\n'
        "printf -- 'running 2 tests\\n%s --- FAILED\\n\\nfailures:\\n\\n---- %s stdout ----\\n"
        "panicked\\n\\ntest result: FAILED. 1 passed; 1 failed; finished in 0.0%ds\\n' "
        '"$name" "$name" $RANDOM\nexit 101\n'
    )
    result = _run_tz_matrix(tmp_path, "cargo", body, "engine")
    assert result.returncode == 1, result.stdout
    assert "존마다 결과가 다르고 대조군은 동일하다 — 시간대 결함이다" in result.stdout


def test_tz_matrix_control_only_failure_is_unstable_not_pass(tmp_path: Path) -> None:
    # 네 존은 통과, 다섯 번째 실행(대조군)만 실패.
    body = (
        'n=$(( $(cat "$COUNTER" 2>/dev/null || echo 0) + 1 )); echo $n > "$COUNTER"\n'
        'if [ $n -le 4 ]; then printf -- "--- PASS: TestBudget (0.10s)\\nok  \\tgithub.com/x/feed\\t0.1s\\n"; exit 0; fi\n'
        "printf -- '--- FAIL: TestBudget (0.30s)\\nFAIL\\n'; exit 1\n"
    )
    result = _run_tz_matrix(tmp_path, "go", body, "feed", "--strict")
    assert result.returncode == 1, result.stdout
    assert "대조군(같은 존 재실행)이 첫 실행과 달랐다" in result.stdout
    assert "계약 유지" not in result.stdout


def test_tz_matrix_zero_tests_is_not_run_and_real_pass_is_pass(tmp_path: Path) -> None:
    zero = _run_tz_matrix(
        tmp_path / "zero", "go", 'printf "?   \\tgithub.com/x/feed\\t[no test files]\\n"\n',
        "feed", "--strict",
    )
    assert zero.returncode == 1, zero.stdout
    assert "0건 실행" in zero.stdout
    assert "계약 유지" not in zero.stdout

    passing = _run_tz_matrix(
        tmp_path / "pass", "go",
        'printf -- "--- PASS: TestUnit (0.00s)\\nok  \\tgithub.com/x/feed\\t0.%ds\\n" $RANDOM\n',
        "feed", "--strict",
    )
    assert passing.returncode == 0, passing.stdout
    assert "모든 TZ 에서 동일하게 통과 — 계약 유지" in passing.stdout


def test_tz_matrix_go_package_with_only_skipped_tests_is_not_run(tmp_path: Path) -> None:
    # 실제 `go test -v` 형식: Redis 전용 패키지는 전부 t.Skip(상위 시험은 하위가 전부
    # 건너뛰어도 PASS 로 찍힌다), 다른 패키지는 실제 통과.
    template = (
        "printf -- '=== RUN   TestRedisReplay\\n    x_test.go:9: REDIS_TEST_URL unset\\n"
        "--- {redis} TestRedisReplay (0.00s)\\n=== RUN   TestParent\\n=== RUN   TestParent/sub\\n"
        "--- PASS: TestParent (0.00s)\\n    --- SKIP: TestParent/sub (0.00s)\\nPASS\\n"
        "ok  \\tgithub.com/x/feed/redisonly\\t0.01s\\n=== RUN   TestUnit\\n"
        "--- PASS: TestUnit (0.00s)\\nPASS\\nok  \\tgithub.com/x/feed\\t0.02s\\n'\n"
    )
    skipped = _run_tz_matrix(
        tmp_path / "skip", "go", template.format(redis="SKIP:"), "feed", "--strict"
    )
    assert skipped.returncode == 1, skipped.stdout
    assert "0건 실행" in skipped.stdout
    assert "전부 건너뜀: github.com/x/feed/redisonly" in skipped.stdout
    assert "계약 유지" not in skipped.stdout

    ran = _run_tz_matrix(
        tmp_path / "ran", "go", template.format(redis="PASS:"), "feed", "--strict"
    )
    assert ran.returncode == 0, ran.stdout
    assert "계약 유지" in ran.stdout


def _run_ruff_upi_checker(
    manifest_path: Path,
    diagnostics_path: Path,
    source_root: Path,
    *extra: str,
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [
            os.fspath(ROOT / "scripts/check-validation-warning-baseline.py"),
            "--manifest",
            os.fspath(manifest_path),
            "--tool",
            "ruff-upi",
            "--package",
            "fixture-package",
            "--source-root",
            os.fspath(source_root),
            "--input",
            os.fspath(diagnostics_path),
            *extra,
        ],
        text=True,
        capture_output=True,
        check=False,
    )


def _ruff_upi_diagnostic(
    source_root: Path, relative: str, code: str, row: int, end_row: int | None = None
) -> dict[str, object]:
    return {
        "cell": None,
        "code": code,
        "filename": os.fspath(source_root / relative),
        "location": {"row": row, "column": 1},
        "end_location": {"row": end_row or row, "column": 20},
        "message": f"fixture {code}",
    }


def _write_ruff_upi_fixture(
    tmp_path: Path,
    violations: dict[str, int] | None,
    diagnostics: list[dict[str, object]],
) -> tuple[Path, Path]:
    manifest = {
        "schema_version": 1,
        "baselines": [
            {
                "tool": "ruff",
                "version": "fixture",
                "package": "other-package",
                "warning_counts": {},
            }
        ],
    }
    if violations is not None:
        manifest["baselines"].append(
            {
                "tool": "ruff-upi",
                "version": "fixture",
                "package": "fixture-package",
                "select": ["UP", "I"],
                "captured_at_head": "fixture",
                "violation_count": sum(violations.values()),
                "violations": violations,
            }
        )
    manifest_path = tmp_path / "baseline.json"
    manifest_path.write_text(json.dumps(manifest), encoding="utf-8")
    diagnostics_path = tmp_path / "ruff-upi.json"
    diagnostics_path.write_text(json.dumps(diagnostics), encoding="utf-8")
    return manifest_path, diagnostics_path


def _ruff_upi_source(tmp_path: Path, relative: str, text: str) -> Path:
    source_root = tmp_path / "src"
    target = source_root / relative
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(text, encoding="utf-8")
    return source_root


FIXTURE_SOURCE = "from typing import Optional\n\nx: Optional[int] = None\n"


def test_ruff_upi_checker_fails_on_one_new_violation_with_empty_baseline(
    tmp_path: Path,
) -> None:
    source_root = _ruff_upi_source(tmp_path, "pkg/mod.py", FIXTURE_SOURCE)
    manifest_path, diagnostics_path = _write_ruff_upi_fixture(
        tmp_path, {}, [_ruff_upi_diagnostic(source_root, "pkg/mod.py", "UP045", 3)]
    )

    result = _run_ruff_upi_checker(manifest_path, diagnostics_path, source_root, "--check")

    assert result.returncode == 1, result.stdout + result.stderr
    assert "actual=1, allowed=0, new=1, stale=0" in result.stdout
    assert "신규 위반 1" in result.stdout
    assert "pkg/mod.py:3 UP045" in result.stdout


def test_ruff_upi_write_baseline_then_check_passes_and_keeps_other_entries(
    tmp_path: Path,
) -> None:
    source_root = _ruff_upi_source(tmp_path, "pkg/mod.py", FIXTURE_SOURCE)
    diagnostics = [
        _ruff_upi_diagnostic(source_root, "pkg/mod.py", "UP045", 3),
        _ruff_upi_diagnostic(source_root, "pkg/mod.py", "UP035", 1),
    ]
    manifest_path, diagnostics_path = _write_ruff_upi_fixture(
        tmp_path, None, diagnostics
    )

    written = _run_ruff_upi_checker(
        manifest_path,
        diagnostics_path,
        source_root,
        "--write-baseline",
        "--tool-version",
        "ruff fixture",
        "--captured-at-head",
        "deadbeef",
    )
    assert written.returncode == 0, written.stdout + written.stderr
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    tools = [(entry["tool"], entry["package"]) for entry in manifest["baselines"]]
    assert tools == [("ruff", "other-package"), ("ruff-upi", "fixture-package")]
    entry = manifest["baselines"][1]
    assert entry["version"] == "ruff fixture"
    assert entry["captured_at_head"] == "deadbeef"
    assert entry["select"] == ["UP", "I"]
    assert entry["violation_count"] == 2
    assert sorted(key.split("|")[:2] for key in entry["violations"]) == [
        ["pkg/mod.py", "UP035"],
        ["pkg/mod.py", "UP045"],
    ]

    checked = _run_ruff_upi_checker(manifest_path, diagnostics_path, source_root, "--check")
    assert checked.returncode == 0, checked.stdout + checked.stderr
    assert "actual=2, allowed=2, new=0, stale=0" in checked.stdout
    assert "신규 위반 0" in checked.stdout


def test_ruff_upi_checker_reports_stale_entries_without_failing(
    tmp_path: Path,
) -> None:
    source_root = _ruff_upi_source(tmp_path, "pkg/mod.py", FIXTURE_SOURCE)
    diagnostics = [_ruff_upi_diagnostic(source_root, "pkg/mod.py", "UP045", 3)]
    manifest_path, diagnostics_path = _write_ruff_upi_fixture(
        tmp_path, None, diagnostics
    )
    written = _run_ruff_upi_checker(
        manifest_path,
        diagnostics_path,
        source_root,
        "--write-baseline",
        "--tool-version",
        "ruff fixture",
        "--captured-at-head",
        "deadbeef",
    )
    assert written.returncode == 0, written.stdout + written.stderr
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    manifest["baselines"][1]["violations"]["pkg/gone.py|I001|0000000000000000"] = 1
    manifest["baselines"][1]["violation_count"] = 2
    manifest_path.write_text(json.dumps(manifest), encoding="utf-8")

    result = _run_ruff_upi_checker(manifest_path, diagnostics_path, source_root, "--check")

    assert result.returncode == 0, result.stdout + result.stderr
    assert "actual=1, allowed=2, new=0, stale=1" in result.stdout
    assert "stale baseline entries (정리 권고, 실패 아님): 1" in result.stdout
    assert "pkg/gone.py|I001|0000000000000000" in result.stdout
    assert "신규 위반 0" in result.stdout


def test_ruff_upi_checker_matches_across_line_number_shift(tmp_path: Path) -> None:
    source_root = _ruff_upi_source(tmp_path, "pkg/mod.py", FIXTURE_SOURCE)
    manifest_path, diagnostics_path = _write_ruff_upi_fixture(
        tmp_path, None, [_ruff_upi_diagnostic(source_root, "pkg/mod.py", "UP045", 3)]
    )
    written = _run_ruff_upi_checker(
        manifest_path,
        diagnostics_path,
        source_root,
        "--write-baseline",
        "--tool-version",
        "ruff fixture",
        "--captured-at-head",
        "deadbeef",
    )
    assert written.returncode == 0, written.stdout + written.stderr

    # Insert two lines above the violation: same code, new row number.
    (source_root / "pkg/mod.py").write_text(
        "# shifted\n# shifted\n" + FIXTURE_SOURCE, encoding="utf-8"
    )
    diagnostics_path.write_text(
        json.dumps([_ruff_upi_diagnostic(source_root, "pkg/mod.py", "UP045", 5)]),
        encoding="utf-8",
    )
    shifted = _run_ruff_upi_checker(manifest_path, diagnostics_path, source_root, "--check")
    assert shifted.returncode == 0, shifted.stdout + shifted.stderr
    assert "actual=1, allowed=1, new=0, stale=0" in shifted.stdout

    # Changing the offending line itself is a new violation (and the old one is stale).
    (source_root / "pkg/mod.py").write_text(
        "from typing import Optional\n\ny: Optional[str] = None\n", encoding="utf-8"
    )
    diagnostics_path.write_text(
        json.dumps([_ruff_upi_diagnostic(source_root, "pkg/mod.py", "UP045", 3)]),
        encoding="utf-8",
    )
    changed = _run_ruff_upi_checker(manifest_path, diagnostics_path, source_root, "--check")
    assert changed.returncode == 1, changed.stdout + changed.stderr
    assert "actual=1, allowed=1, new=1, stale=1" in changed.stdout


def test_ruff_upi_checker_rejects_write_baseline_for_other_tools(tmp_path: Path) -> None:
    manifest_path, diagnostics_path = _write_ruff_upi_fixture(tmp_path, {}, [])
    result = subprocess.run(
        [
            os.fspath(ROOT / "scripts/check-validation-warning-baseline.py"),
            "--manifest",
            os.fspath(manifest_path),
            "--tool",
            "ruff",
            "--input",
            os.fspath(diagnostics_path),
            "--write-baseline",
        ],
        text=True,
        capture_output=True,
        check=False,
    )
    assert result.returncode == 2
    assert "apply only to --tool ruff-upi" in result.stderr


def test_validate_all_runs_ruff_upi_baseline_for_three_packages() -> None:
    script = (ROOT / "scripts/validate-all.sh").read_text(encoding="utf-8")
    assert "--tool ruff-upi" in script
    assert "--select UP,I --output-format=json" in script
    stage = script.split("ruff_upi_packages=(", 1)[1].split(")", 1)[0].split()
    assert stage == [
        "apps/context-service",
        "apps/open-trading-api",
        "apps/tradingagents",
    ]
    # The existing TradingAgents F/B baseline stage stays intact next to it.
    assert "--tool ruff \\" in script
    assert script.index("TradingAgents Ruff warning baseline") < script.index(
        "ruff_upi_packages=("
    )


def test_ts_ast_extractor_output_larger_than_pipe_buffer_is_not_truncated() -> None:
    # process.exit() right after stdout.write dropped the unflushed rest (8/16 KiB JSON).
    import time

    source = "export function P(){return (<div>" + "".join(
        f'<span className="c{i}" data-x={{v{i}}} />' for i in range(3000)
    ) + "</div>);}"
    proc = subprocess.Popen(
        ["node", os.fspath(ROOT / "tests/architecture/ts_ast_extract.mjs"), "--jsx"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
    )
    assert proc.stdin is not None
    proc.stdin.write(source.encode())
    proc.stdin.close()
    time.sleep(1)  # a slow reader: the >64 KiB output cannot fit in the pipe meanwhile
    stdout, stderr = proc.communicate(timeout=60)
    assert proc.returncode == 0, stderr.decode()
    assert len(stdout) > 64 * 1024
    assert len(json.loads(stdout)) == 3001


def test_container_python_keeps_image_python_when_node_is_a_system_binary(tmp_path: Path) -> None:
    """SW-INT2-F2 B1: a node in /usr/bin (apt, NodeSource) must not mount /usr over the image."""
    import shutil

    import pytest

    docker = shutil.which("docker")
    if docker is None or subprocess.run([docker, "info"], capture_output=True).returncode != 0:
        pytest.skip("docker daemon is not reachable from this interpreter")
    fake_bin = tmp_path / "bin"
    fake_bin.mkdir()
    # Any real (non-symlink) file in /usr/bin resolves to the root /usr, like apt /usr/bin/node.
    system_file = next(p for p in sorted(Path("/usr/bin").iterdir()) if p.is_file() and not p.is_symlink())
    (fake_bin / "node").symlink_to(system_file)
    env = {**os.environ, "PATH": f"{fake_bin}:/usr/bin:{os.environ.get('PATH', '')}"}
    result = subprocess.run(
        [str(ROOT / "scripts/container-python.sh"), "-c", "import sys; print(sys.version_info[0])"],
        cwd=ROOT, env=env, capture_output=True, text=True, timeout=900,
    )
    assert result.returncode == 0, result.stderr[-2000:]
    assert result.stdout.strip().endswith("3")
