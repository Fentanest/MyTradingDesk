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
import re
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
    tmp_path: Path,
    diagnostics: list[dict[str, object]],
    allow_symbols: list[str],
    code: str = "dead_code",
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
                        "code": code,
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


def test_warning_checker_matches_only_the_exact_unused_import_group(tmp_path: Path) -> None:
    def warning(symbols: str, line: int, file_name: str = "src/fixture.rs") -> dict:
        diagnostic = _dead_code_warning("fixture", line)
        message = diagnostic["message"]
        message["message"] = f"unused imports: {symbols}"
        message["code"]["code"] = "unused_imports"
        message["spans"][0]["file_name"] = file_name
        return diagnostic

    allowed = ["Pin as HistoryCachePin, set_owner as set_history_owner"]
    symbols = "`Pin as HistoryCachePin` and `set_owner as set_history_owner`"
    exact = warning(symbols, 10)
    manifest, diagnostics = _write_dead_code_fixture(
        tmp_path, [exact], allowed, "unused_imports"
    )
    accepted = _run_warning_checker(manifest, diagnostics)
    assert accepted.returncode == 0, accepted.stdout
    assert "unused_imports allowlist exact matches: 1" in accepted.stdout

    wrong_file = warning(symbols, 10, "src/other.rs")
    extra_import = warning(f"{symbols}, and `unexpected`", 20)
    manifest, diagnostics = _write_dead_code_fixture(
        tmp_path, [exact, wrong_file, extra_import], allowed, "unused_imports"
    )
    rejected = _run_warning_checker(manifest, diagnostics)
    assert rejected.returncode == 1, rejected.stdout
    assert "unused_imports: 2/0" in rejected.stdout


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

    if suite == "context-full":
        for fixture in (
            "tests/e2e/fixtures/disclosure-ratios.json",
            "apps/open-trading-api/contracts/domestic-stock-code-cases.json",
        ):
            (fake_root / fixture).parent.mkdir(parents=True, exist_ok=True)
            (fake_root / fixture).write_bytes((ROOT / fixture).read_bytes())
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
    body = r'''printf '%s\n' "$@" >> "$COUNTER.args"
for arg; do
    case "$arg" in *:/src:ro)
        for fixture in tests/e2e/fixtures/disclosure-ratios.json \
            apps/open-trading-api/contracts/domestic-stock-code-cases.json; do
            cmp "$TZ_MATRIX_ROOT/$fixture" "${arg%:/src:ro}/$fixture" || exit 1
        done;;
    esac
done
echo "3 passed in 0.1s"
'''
    result = _run_tz_matrix(
        tmp_path, "docker", body, "context-full", "--strict",
        extra_env={"TMPDIR": os.fspath(tmpdir)},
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


def test_tz_matrix_control_failure_excerpt_names_failing_test(tmp_path: Path) -> None:
    # #90: 네 존은 통과, 대조군만 실패. 대조군 출력을 전혀 남기지 않아 어느 시험이
    # 깨졌는지 알 수 없었다. 발췌의 `head -8` 밖으로 밀린 Go 실패 위치 줄도 남아야 한다.
    body = (
        'n=$(( $(cat "$COUNTER" 2>/dev/null || echo 0) + 1 )); echo $n > "$COUNTER"\n'
        'if [ $n -le 4 ]; then printf -- "--- PASS: TestBudget (0.10s)\\n'
        'ok  \\tgithub.com/x/feed\\t0.1s\\n"; exit 0; fi\n'
        'printf -- "--- FAIL: TestControlOnly (0.30s)\\n"\n'
        "for i in 1 2 3 4 5 6 7; do "
        "printf -- '--- FAIL: TestFiller%s (0.30s)\\n' \"$i\"; done\n"
        "printf '    feed_test.go:87: control replay mismatch\\nFAIL\\n'\n"
        "exit 1\n"
    )
    result = _run_tz_matrix(tmp_path, "go", body, "feed", "--strict")
    assert result.returncode == 1, result.stdout
    assert "TestControlOnly" in result.stdout
    assert "feed_test.go:87: control replay mismatch" in result.stdout
    assert "대조군 TZ=UTC ❌ 실패 (exit 1)" in result.stdout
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


def test_tz_matrix_writes_each_cell_output_to_evidence_dir(tmp_path: Path) -> None:
    # #92 요구 1: 실패한 칸의 전문이 로그에 없어 원인을 못 봤다. 호출자가 폴더를
    # 지정하면 스위트×존(대조군 포함) 원출력을 칸별 파일로 남기고 그 경로를 알린다.
    body = (
        'printf -- "--- PASS: TestUnit (0.00s)\\n'
        'ok  \\tgithub.com/x/feed\\t0.0${RANDOM}s\\n"\n'
    )
    evidence = tmp_path / "evidence"
    result = _run_tz_matrix(
        tmp_path, "go", body, "feed", "--strict",
        extra_env={"TZ_MATRIX_EVIDENCE_DIR": os.fspath(evidence)},
    )
    assert result.returncode == 0, result.stdout
    assert os.fspath(evidence) in result.stdout
    assert sorted(path.name for path in evidence.iterdir()) == [
        "feed-America_New_York.log",
        "feed-Asia_Seoul.log",
        "feed-Pacific_Kiritimati.log",
        "feed-UTC-control.log",
        "feed-UTC.log",
    ]
    for path in evidence.iterdir():
        assert "--- PASS: TestUnit" in path.read_text(encoding="utf-8"), path

    # 지정이 없으면 종전처럼 아무 파일도 남기지 않는다.
    plain = _run_tz_matrix(tmp_path / "plain", "go", body, "feed", "--strict")
    assert plain.returncode == 0, plain.stdout
    assert "증거:" not in plain.stdout


def _run_gateway_corebin(
    tmp_path: Path, core_bin: str | None, cwd: Path | None = None,
) -> tuple[subprocess.CompletedProcess[str], Path, Path, Path]:
    """Run `tz-matrix-test.sh gateway --strict` with fake cargo/go and log their use."""
    fake_bin = tmp_path / "bin"
    fake_bin.mkdir(parents=True)
    cargo_log, go_log = tmp_path / "cargo.log", tmp_path / "go.log"
    target = tmp_path / "target"
    fake_root = tmp_path / "repo"
    core_dir = fake_root / "apps/open-trading-api/core-engine-rust"
    core_dir.mkdir(parents=True)
    (fake_root / "apps/open-trading-api/api-gateway-go").mkdir(parents=True)
    (core_dir / "Cargo.toml").write_text("[package]\n", encoding="utf-8")
    (fake_bin / "cargo").write_text(
        "#!/usr/bin/env bash\n"
        f'echo "$*" >> "{cargo_log}"\n'
        f'mkdir -p "{target}/debug" && printf "#!/bin/sh\\n" > "{target}/debug/core-engine-rust" '
        f'&& chmod 755 "{target}/debug/core-engine-rust"\n',
        encoding="utf-8",
    )
    (fake_bin / "go").write_text(
        "#!/usr/bin/env bash\n"
        f'echo "${{MTD_CORE_BIN-unset}}" >> "{go_log}"\n'
        "printf -- '--- PASS: TestUnit (0.00s)\\nPASS\\nok  \\tgithub.com/x/gw\\t0.1s\\n'\n",
        encoding="utf-8",
    )
    for tool in ("cargo", "go"):
        (fake_bin / tool).chmod(0o755)
    extra = {"CARGO_TARGET_DIR": os.fspath(target), "MTD_CORE_BIN": core_bin or ""}
    env = os.environ.copy()
    env.update(
        TZ_MATRIX_ROOT=os.fspath(fake_root),
        TZ_MATRIX_GO_CACHE=os.fspath(tmp_path / "gocache"),
        REDIS_TEST_URL="redis://127.0.0.1:6416/15",
        PATH=f"{fake_bin}:{env['PATH']}",
        **extra,
    )
    result = subprocess.run(
        ["bash", os.fspath(ROOT / "scripts/tz-matrix-test.sh"), "gateway", "--strict"],
        cwd=cwd or ROOT, env=env, text=True, capture_output=True, check=False,
    )
    return result, cargo_log, go_log, target


def test_tz_matrix_gateway_passes_valid_prebuilt_core_bin_without_cargo(tmp_path: Path) -> None:
    prebuilt = tmp_path / "prebuilt-core"
    prebuilt.write_text("#!/bin/sh\n", encoding="utf-8")
    prebuilt.chmod(0o755)
    result, cargo_log, go_log, _ = _run_gateway_corebin(tmp_path / "run", os.fspath(prebuilt))
    assert result.returncode == 0, result.stdout + result.stderr
    assert not cargo_log.exists()
    assert go_log.read_text(encoding="utf-8").split() == [os.fspath(prebuilt)] * 5


def test_tz_matrix_gateway_resolves_relative_core_bin_from_caller_cwd(tmp_path: Path) -> None:
    subdir = tmp_path / "subdir"
    subdir.mkdir()
    prebuilt = subdir / "prebuilt-core"
    prebuilt.write_text("#!/bin/sh\n", encoding="utf-8")
    prebuilt.chmod(0o755)
    result, cargo_log, go_log, _ = _run_gateway_corebin(tmp_path / "run", "./prebuilt-core", cwd=subdir)
    assert result.returncode == 0, result.stdout + result.stderr
    assert not cargo_log.exists()
    assert go_log.read_text(encoding="utf-8").split() == [f"{subdir}/./prebuilt-core"] * 5


def test_tz_matrix_gateway_builds_once_and_passes_artifact_when_core_bin_unset(tmp_path: Path) -> None:
    result, cargo_log, go_log, target = _run_gateway_corebin(tmp_path / "run", None)
    assert result.returncode == 0, result.stdout + result.stderr
    assert len(cargo_log.read_text(encoding="utf-8").splitlines()) == 1
    assert go_log.read_text(encoding="utf-8").split() == [f"{target}/debug/core-engine-rust"] * 5


def test_tz_matrix_gateway_invalid_core_bin_fails_strict(tmp_path: Path) -> None:
    result, cargo_log, go_log, _ = _run_gateway_corebin(tmp_path / "run", os.fspath(tmp_path / "missing"))
    assert result.returncode == 1, result.stdout + result.stderr
    assert "MTD_CORE_BIN 이 유효한 실행 파일이 아닙니다" in result.stderr
    assert not cargo_log.exists() and not go_log.exists()


def test_validate_all_prebuilds_and_exports_core_bin_before_consumers() -> None:
    text = (ROOT / "scripts/validate-all.sh").read_text(encoding="utf-8")
    prebuild = text.index("Core engine binary prebuild (MTD_CORE_BIN)")
    export = text.index("export MTD_CORE_BIN")
    assert prebuild < export < text.index('"${ROOT}/scripts/tz-matrix-test.sh"')
    assert export < text.index("${ROOT}/scripts/test-wts-startup.py")
    assert export < text.index('go test ./...')


SCRIPTS_TEST_EXCLUSIONS = {
    "scripts/tests/n15-writer-reader-gateway-roundtrip.sh": (
        "manual cross-process integration gate: starts an isolated Docker Redis container, "
        "a real Go gateway server process and a cargo test; intentionally excluded from validate-all"
    ),
}


def _validate_all_scripts_test_entries(array_name: str) -> set[str]:
    script = (ROOT / "scripts/validate-all.sh").read_text(encoding="utf-8")
    marker = f"{array_name}=("
    assert marker in script, f"validate-all.sh 에 {marker} 목록이 없습니다"
    body = script.split(marker, 1)[1].split("\n)", 1)[0]
    return set(re.findall(r'"\$\{ROOT\}/(scripts/tests/[^"]+)"', body))


def test_scripts_tests_are_registered_in_validate_all_or_explicitly_excluded() -> None:
    directory = ROOT / "scripts/tests"
    discovered = {
        "shell": sorted(f"scripts/tests/{path.name}" for path in directory.glob("*.sh")),
        "python": sorted(f"scripts/tests/{path.name}" for path in directory.glob("test_*.py")),
    }
    registered = {
        "shell": _validate_all_scripts_test_entries("shell_tests"),
        "python": _validate_all_scripts_test_entries("python_tests"),
    }
    for relative, reason in SCRIPTS_TEST_EXCLUSIONS.items():
        assert reason.strip(), f"exclusion reason missing: {relative}"
    problems = []
    for kind, paths in discovered.items():
        for relative in paths:
            if relative in registered[kind] or relative in SCRIPTS_TEST_EXCLUSIONS:
                continue
            problems.append(f"{kind} test not registered or excluded: {relative}")
    assert not problems, "\n".join(problems)


def test_scripts_python_tests_collect_in_standard_runner() -> None:
    directory = ROOT / "scripts/tests"
    problems = []
    for test_file in sorted(directory.glob("test_*.py")):
        result = subprocess.run(
            [
                sys.executable,
                "-m",
                "pytest",
                "--collect-only",
                "-q",
                "-p",
                "no:cacheprovider",
                os.fspath(test_file),
            ],
            cwd=ROOT,
            capture_output=True,
            text=True,
            check=False,
        )
        if result.returncode != 0:
            problems.append(
                f"{test_file.relative_to(ROOT)} collection exit {result.returncode}:\n"
                f"{result.stdout[-1200:]}{result.stderr[-1200:]}"
            )
    assert not problems, "\n\n".join(problems)


def test_tz_matrix_timeout_names_go_tests_in_zone_and_control_summary(
    tmp_path: Path,
) -> None:
    # #92 요구 3: Go 시간 초과는 `--- FAIL` 없이 panic 과 `running tests:` 목록만
    # 찍혀 실패 서명이 비고, 어느 시험이 걸렸는지 로그에서 알 수 없었다.
    timeout_body = (
        "printf 'panic: test timed out after 10m0s\\n\\trunning tests:\\n"
        "\\t\\tTestHandlersSlow (9m58s)\\n\\t\\tTestHandlersSlow/sub (9m57s)\\n"
        "\\ngoroutine 1 [running]:\\n'\n"
        "exit 1\n"
    )
    zone = _run_tz_matrix(tmp_path / "zone", "go", timeout_body, "feed")
    assert "⏱ 시간 초과 시험: TestHandlersSlow, TestHandlersSlow/sub" in zone.stdout

    # 존은 통과하고 대조군만 시간 초과로 죽는 경우도 같은 이름 요약이 필요하다.
    control_body = (
        'n=$(( $(cat "$COUNTER" 2>/dev/null || echo 0) + 1 )); echo $n > "$COUNTER"\n'
        'if [ $n -le 4 ]; then printf -- "--- PASS: TestUnit (0.10s)\\n'
        'ok  \\tgithub.com/x/feed\\t0.1s\\n"; exit 0; fi\n'
        "printf 'panic: test timed out after 10m0s\\n\\trunning tests:\\n"
        "\\t\\tTestControlHang (9m59s)\\n'\n"
        "exit 1\n"
    )
    control = _run_tz_matrix(tmp_path / "control", "go", control_body, "feed")
    assert "대조군 TZ=UTC ❌ 실패 (exit 1)" in control.stdout
    assert "⏱ 시간 초과 시험: TestControlHang" in control.stdout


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


def test_validate_all_full_wires_tradingagents_product_image_pytest() -> None:
    """L4: validate-all --full runs full apps/tradingagents/tests in an offline RO product image."""
    validate_script = (ROOT / "scripts/validate-all.sh").read_text(encoding="utf-8")
    runner_path = ROOT / "scripts/container-tradingagents-python.sh"
    assert runner_path.is_file() and os.access(runner_path, os.X_OK)
    runner_code = "\n".join(
        line
        for line in runner_path.read_text(encoding="utf-8").splitlines()
        if not line.lstrip().startswith("#")
    )

    baseline_marker = 'if [[ "${validation_mode}" == "baseline" ]]; then'
    assert baseline_marker in validate_script
    mode_block = validate_script.split(baseline_marker, 1)[1].split("\nfi\n", 1)[0]
    baseline_branch, full_branch = mode_block.split("\nelse\n", 1)

    assert "container-tradingagents-python.sh" not in baseline_branch
    assert "container-tradingagents-python.sh" in full_branch
    full_code = "\n".join(
        line for line in full_branch.splitlines() if not line.lstrip().startswith("#")
    )
    assert "-m pytest -q -o cache_dir=/tmp/pytest-cache tests" in full_code
    assert "--ignore" not in full_code

    assert 'ta_dir="${ROOT}/apps/tradingagents"' in runner_code
    assert '${ta_dir}/Dockerfile' in runner_code
    assert 'mytradingdesk-tradingagents-base:' in runner_code
    assert 'mytradingdesk-test-tradingagents:' in runner_code
    assert "--network none" in runner_code
    assert ':/src:ro' in runner_code
    assert "PYTHONPATH=/src/apps/tradingagents" in runner_code
    assert "--exclude='.env*'" in runner_code
    assert "--exclude='data'" in runner_code
    assert "DEEPSEEK_API_KEY=placeholder" in runner_code
    assert "TRADINGAGENTS_CREDENTIALS_DIR=" in runner_code
    assert "TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES=" in runner_code
    assert "local/wts-" not in runner_code
    assert "fentanest/" not in runner_code


def test_container_tradingagents_python_imports_mounted_worktree_source() -> None:
    """Product-image test runner must import live worktree tradingagents over image site-packages."""
    import shutil

    import pytest

    docker = shutil.which("docker")
    if (
        docker is None
        or subprocess.run([docker, "info"], capture_output=True, check=False).returncode != 0
    ):
        pytest.skip("docker daemon is not reachable from this interpreter")

    result = subprocess.run(
        [
            str(ROOT / "scripts/container-tradingagents-python.sh"),
            "-c",
            (
                "import fastapi, markdown, tradingagents; "
                "assert tradingagents.__file__.startswith('/src/apps/tradingagents/'), "
                "tradingagents.__file__; "
                "print(tradingagents.__file__)"
            ),
        ],
        cwd=ROOT,
        capture_output=True,
        text=True,
        timeout=900,
        check=False,
    )
    assert result.returncode == 0, result.stderr[-2000:]
    assert result.stdout.strip().startswith("/src/apps/tradingagents/")
