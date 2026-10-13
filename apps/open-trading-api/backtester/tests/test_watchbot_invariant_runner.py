from __future__ import annotations

import importlib.util
from pathlib import Path

import httpx
from validation.build_intraday_execution_manifest import (
    DEFAULT_MATRIX_PATH,
    build_manifest,
    load_matrix,
)

BACKTESTER_ROOT = Path(__file__).resolve().parents[1]
TEMPLATES_DIR = BACKTESTER_ROOT / "templates_experimental"
RUNNER_SCRIPT = BACKTESTER_ROOT / "validation" / "run_watchbot_invariant_manifest.py"


def _load_runner_module():
    spec = importlib.util.spec_from_file_location("watchbot_invariant_runner", RUNNER_SCRIPT)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_watchbot_invariant_runner_builds_dry_run_plan_with_symbols() -> None:
    runner = _load_runner_module()
    manifest = build_manifest(load_matrix(DEFAULT_MATRIX_PATH), TEMPLATES_DIR)

    plan = runner.build_watchbot_plan(
        manifest,
        base_url="http://127.0.0.1:2997",
        mode="prod",
        workspace_kind="dry-run",
        user_id="default",
        evaluation_interval_seconds=60,
        quantity_per_trade=1,
        position_limit_amount=1_000_000,
        paper_starting_cash=10_000_000,
        execution_provider="kis",
    )

    assert plan["watchbot_invariant_runs"]
    for run in plan["watchbot_invariant_runs"]:
        assert run["symbols"]
        assert run["create_payload"]["strategy_id"] == run["strategy_id"]
        assert run["create_payload"]["signal_timeframe"] == run["signal_timeframe"]
        assert run["create_payload"]["stocks"][0]["code"] == run["symbols"][0]
        assert run["create_payload"]["commission_rate_pct"] == run["execution_costs_pct"]["commission_rate_pct"]
        assert run["create_payload"]["tax_rate_pct"] == run["execution_costs_pct"]["tax_rate_pct"]
        assert run["create_payload"]["slippage_rate_pct"] == run["execution_costs_pct"]["slippage_rate_pct"]
        assert run["create_url"].endswith("/api/auto-trading/dry-run/jobs?mode=prod")
        assert "/api/auto-trading/dry-run/jobs/{job_id}/run-now?mode=prod" in run["run_now_url_template"]
        assert "curl -sS -X POST" in run["create_curl"]


def test_watchbot_invariant_runner_execute_flow_creates_runs_and_deletes_job() -> None:
    runner = _load_runner_module()
    manifest = {
        "version": "test",
        "description": "watch-bot invariant manifest",
        "backtest_smoke_runs": [
            {
                "strategy_id": "opening_range_breakout_15m",
                "signal_timeframe": "15m",
                "symbols": ["005930"],
            }
        ],
        "watchbot_invariant_runs": [
            {
                "strategy_id": "opening_range_breakout_15m",
                "signal_timeframe": "15m",
                "symbols": ["005930"],
                "template_path": str(TEMPLATES_DIR / "opening_range_breakout_15m.kis.yaml"),
                "watch_bot": {
                    "signal_timeframe": "15m",
                    "time_window": {
                        "allow_entry_after_hhmm": "0905",
                        "allow_entry_before_hhmm": "1430",
                        "force_exit_at_hhmm": "1510",
                        "allow_overnight": False,
                    },
                },
                "execution_costs_pct": {
                    "commission_rate_pct": 0.015,
                    "tax_rate_pct": 0.2,
                    "slippage_rate_pct": 0.1,
                },
                "checks": ["run-now smoke"],
            }
        ],
    }
    plan = runner.build_watchbot_plan(
        manifest,
        base_url="http://127.0.0.1:2997",
        mode="prod",
        workspace_kind="dry-run",
        user_id="default",
        evaluation_interval_seconds=60,
        quantity_per_trade=1,
        position_limit_amount=1_000_000,
        paper_starting_cash=10_000_000,
        execution_provider="kis",
    )

    def handler(request: httpx.Request) -> httpx.Response:
        path = request.url.path
        if request.method == "POST" and path == "/api/auto-trading/dry-run/jobs":
            return httpx.Response(200, json={"status": "success", "data": {"config": {"id": "watch-1"}}})
        if request.method == "POST" and path == "/api/auto-trading/dry-run/jobs/watch-1/run-now":
            return httpx.Response(200, json={"status": "success", "data": {"config": {"id": "watch-1"}}})
        if request.method == "GET" and path == "/api/auto-trading/dry-run/jobs/watch-1":
            return httpx.Response(
                200,
                json={
                    "status": "success",
                    "data": {
                        "config": {
                            "id": "watch-1",
                            "commission_rate_pct": 0.015,
                            "tax_rate_pct": 0.2,
                            "slippage_rate_pct": 0.1,
                        }
                    },
                },
            )
        if request.method == "GET" and path == "/api/auto-trading/dry-run/jobs/watch-1/stocks/005930":
            return httpx.Response(200, json={"status": "success", "data": {"stock": {"code": "005930"}}})
        if request.method == "DELETE" and path == "/api/auto-trading/dry-run/jobs/watch-1":
            return httpx.Response(200, json={"status": "success", "job_id": "watch-1"})
        raise AssertionError(f"unexpected request: {request.method} {path}")

    original_client = runner.httpx.Client

    class _MockClient:
        def __init__(self, *args, **kwargs):
            # runner.httpx and this module share the same httpx module object.
            self._client = original_client(transport=httpx.MockTransport(handler))

        def post(self, *args, **kwargs):
            return self._client.post(*args, **kwargs)

        def get(self, *args, **kwargs):
            return self._client.get(*args, **kwargs)

        def delete(self, *args, **kwargs):
            return self._client.delete(*args, **kwargs)

        def close(self):
            self._client.close()

    runner.httpx.Client = _MockClient
    try:
        result = runner.execute_plan(plan, timeout_seconds=1.0)
    finally:
        runner.httpx.Client = original_client

    assert result["executed_runs"][0]["job_id"] == "watch-1"
    assert result["executed_runs"][0]["stock_code"] == "005930"
    assert result["executed_runs"][0]["expected_execution_costs"]["commission_rate_pct"] == 0.015
    assert result["executed_runs"][0]["delete"]["job_id"] == "watch-1"
