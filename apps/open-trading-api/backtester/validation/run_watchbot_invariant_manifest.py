#!/usr/bin/env python3
"""Render or run watch-bot invariant smoke requests from the execution manifest.

Default behavior is dry-run: render the request plan and concrete HTTP targets.
Use `--execute` to actually create a dry-run watch-bot job, trigger `run-now`,
fetch job and stock detail, then delete the smoke job.
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Any
from urllib.parse import quote

import httpx
import yaml


BACKTESTER_ROOT = Path(__file__).resolve().parents[1]
if str(BACKTESTER_ROOT) not in sys.path:
    sys.path.insert(0, str(BACKTESTER_ROOT))

from validation.build_intraday_execution_manifest import (  # type: ignore
    DEFAULT_MATRIX_PATH,
    DEFAULT_TEMPLATES_DIR,
    build_manifest,
    load_matrix,
)


DEFAULT_BASE_URL = "http://127.0.0.1:2997"
DEFAULT_USER_ID = "default"
DEFAULT_WORKSPACE_KIND = "dry-run"


def load_manifest(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def normalize_base_url(base_url: str) -> str:
    return base_url.rstrip("/")


def workspace_prefix(workspace_kind: str) -> str:
    kind = workspace_kind.strip().lower()
    if kind == "live-order":
        return "/api/auto-trading/live-order"
    return "/api/auto-trading/dry-run"


def create_job_url(base_url: str, workspace_kind: str, mode: str) -> str:
    return (
        f"{normalize_base_url(base_url)}"
        f"{workspace_prefix(workspace_kind)}/jobs?mode={quote(mode)}"
    )


def job_detail_url(base_url: str, workspace_kind: str, job_id: str, mode: str) -> str:
    return (
        f"{normalize_base_url(base_url)}"
        f"{workspace_prefix(workspace_kind)}/jobs/{quote(job_id)}?mode={quote(mode)}"
    )


def run_now_url(base_url: str, workspace_kind: str, job_id: str, mode: str) -> str:
    return (
        f"{normalize_base_url(base_url)}"
        f"{workspace_prefix(workspace_kind)}/jobs/{quote(job_id, safe='{}')}/run-now?mode={quote(mode)}"
    )


def stock_detail_url(
    base_url: str,
    workspace_kind: str,
    job_id: str,
    stock_code: str,
    mode: str,
) -> str:
    return (
        f"{normalize_base_url(base_url)}"
        f"{workspace_prefix(workspace_kind)}/jobs/{quote(job_id)}/stocks/{quote(stock_code)}"
        f"?mode={quote(mode)}"
    )


def delete_job_url(base_url: str, workspace_kind: str, job_id: str, mode: str) -> str:
    return (
        f"{normalize_base_url(base_url)}"
        f"{workspace_prefix(workspace_kind)}/jobs/{quote(job_id)}?mode={quote(mode)}"
    )


def load_template_doc(path: str) -> dict[str, Any]:
    return yaml.safe_load(Path(path).read_text(encoding="utf-8")) or {}


def strategy_display_name(doc: dict[str, Any], strategy_id: str) -> str:
    strategy = doc.get("strategy") or {}
    name = str(strategy.get("name") or "").strip()
    return name or strategy_id


def default_strategy_params(doc: dict[str, Any]) -> dict[str, Any]:
    params = (doc.get("strategy") or {}).get("params") or {}
    out: dict[str, Any] = {}
    for key, value in params.items():
        if isinstance(value, dict) and "default" in value:
            out[str(key)] = value["default"]
    return out


def stock_entries(symbols: list[str]) -> list[dict[str, Any]]:
    return [
        {
            "code": symbol,
            "name": symbol,
            "exchange": "KRX",
            "exchange_name": "KRX",
        }
        for symbol in symbols
    ]


def optional_rate(costs: dict[str, Any], key: str) -> float | None:
    value = costs.get(key)
    return None if value is None else float(value)


def build_create_payload(
    run: dict[str, Any],
    *,
    workspace_kind: str,
    evaluation_interval_seconds: int,
    quantity_per_trade: int,
    position_limit_amount: float,
    paper_starting_cash: float,
    execution_provider: str,
) -> dict[str, Any]:
    doc = load_template_doc(str(run["template_path"]))
    watch_bot = run.get("watch_bot") or {}
    time_window = watch_bot.get("time_window") or {}
    execution_costs = run.get("execution_costs_pct") or {}
    symbols = list(run.get("symbols") or [])
    if not symbols:
        raise ValueError(f"{run['strategy_id']}: watch-bot invariant smoke requires at least one symbol")

    return {
        "name": f"[SMOKE] {strategy_display_name(doc, run['strategy_id'])}",
        "strategy_id": run["strategy_id"],
        "strategy_name": strategy_display_name(doc, run["strategy_id"]),
        "strategy_kind": "template",
        "params": default_strategy_params(doc),
        "stocks": stock_entries(symbols),
        "interval_seconds": max(30, int(evaluation_interval_seconds)),
        "quantity_per_trade": max(1, int(quantity_per_trade)),
        "signal_timeframe": run["signal_timeframe"],
        "position_limit_basis": "amount",
        "position_limit_amount": max(1.0, float(position_limit_amount)),
        "paper_starting_cash": max(1.0, float(paper_starting_cash)),
        "dry_run": workspace_kind.strip().lower() != "live-order",
        "auto_sell": True,
        "enabled": False,
        "cooldown_seconds": 30,
        "entry_allowed_after_hhmm": time_window.get("allow_entry_after_hhmm"),
        "entry_allowed_before_hhmm": time_window.get("allow_entry_before_hhmm"),
        "force_exit_at_hhmm": time_window.get("force_exit_at_hhmm"),
        "allow_overnight": bool(time_window.get("allow_overnight", True)),
        # AU-W-COST: a missing rate stays null (official schedule), never 0.
        "commission_rate_pct": optional_rate(execution_costs, "commission_rate_pct"),
        "tax_rate_pct": optional_rate(execution_costs, "tax_rate_pct"),
        "slippage_rate_pct": optional_rate(execution_costs, "slippage_rate_pct"),
        "execution_provider": execution_provider.strip().lower() or "kis",
        "execution_profile": "paper" if workspace_kind.strip().lower() != "live-order" else "prod",
        "live_confirmed": False,
    }


def build_action_payload(*, workspace_kind: str, execution_provider: str) -> dict[str, Any]:
    return {
        "live_confirmed": False,
        "execution_provider": execution_provider.strip().lower() or "kis",
        "execution_profile": "paper" if workspace_kind.strip().lower() != "live-order" else "prod",
    }


def build_curl_command(method: str, url: str, *, user_id: str, payload: dict[str, Any] | None = None) -> str:
    parts = [
        "curl -sS",
        f"-X {method.upper()}",
        f"'{url}'",
        "-H 'Content-Type: application/json'",
        f"-H 'X-User-Id: {user_id}'",
    ]
    if payload is not None:
        parts.append(f"--data '{json.dumps(payload, ensure_ascii=False)}'")
    return " ".join(parts)


def build_watchbot_plan(
    manifest: dict[str, Any],
    *,
    base_url: str,
    mode: str,
    workspace_kind: str,
    user_id: str,
    evaluation_interval_seconds: int,
    quantity_per_trade: int,
    position_limit_amount: float,
    paper_starting_cash: float,
    execution_provider: str,
    strategy_ids: set[str] | None = None,
) -> dict[str, Any]:
    runs: list[dict[str, Any]] = []
    backtest_symbols = {
        run["strategy_id"]: list(run.get("symbols") or [])
        for run in manifest.get("backtest_smoke_runs", [])
    }
    for run in manifest.get("watchbot_invariant_runs", []):
        strategy_id = run["strategy_id"]
        if strategy_ids and strategy_id not in strategy_ids:
            continue
        symbols = list(run.get("symbols") or backtest_symbols.get(strategy_id, []))
        hydrated_run = dict(run)
        hydrated_run["symbols"] = symbols
        create_payload = build_create_payload(
            hydrated_run,
            workspace_kind=workspace_kind,
            evaluation_interval_seconds=evaluation_interval_seconds,
            quantity_per_trade=quantity_per_trade,
            position_limit_amount=position_limit_amount,
            paper_starting_cash=paper_starting_cash,
            execution_provider=execution_provider,
        )
        action_payload = build_action_payload(
            workspace_kind=workspace_kind,
            execution_provider=execution_provider,
        )
        create_url = create_job_url(base_url, workspace_kind, mode)
        job_placeholder = "{job_id}"
        runs.append(
            {
                "strategy_id": strategy_id,
                "signal_timeframe": run["signal_timeframe"],
                "symbols": symbols,
                "checks": run.get("checks", []),
                "template_path": run.get("template_path"),
                "watch_bot": run.get("watch_bot") or {},
                "execution_costs_pct": run.get("execution_costs_pct") or {},
                "create_payload": create_payload,
                "run_now_payload": action_payload,
                "create_url": create_url,
                "job_detail_url_template": job_detail_url(base_url, workspace_kind, job_placeholder, mode),
                "run_now_url_template": run_now_url(base_url, workspace_kind, job_placeholder, mode),
                "stock_detail_url_template": stock_detail_url(
                    base_url,
                    workspace_kind,
                    job_placeholder,
                    symbols[0],
                    mode,
                ),
                "delete_url_template": delete_job_url(base_url, workspace_kind, job_placeholder, mode),
                "create_curl": build_curl_command("POST", create_url, user_id=user_id, payload=create_payload),
                "run_now_curl_template": build_curl_command(
                    "POST",
                    run_now_url(base_url, workspace_kind, job_placeholder, mode),
                    user_id=user_id,
                    payload=action_payload,
                ),
                "job_detail_curl_template": build_curl_command(
                    "GET",
                    job_detail_url(base_url, workspace_kind, job_placeholder, mode),
                    user_id=user_id,
                ),
                "stock_detail_curl_template": build_curl_command(
                    "GET",
                    stock_detail_url(base_url, workspace_kind, job_placeholder, symbols[0], mode),
                    user_id=user_id,
                ),
                "delete_curl_template": build_curl_command(
                    "DELETE",
                    delete_job_url(base_url, workspace_kind, job_placeholder, mode),
                    user_id=user_id,
                ),
            }
        )

    return {
        "version": manifest.get("version", "unknown"),
        "description": manifest.get("description", "").strip(),
        "base_url": normalize_base_url(base_url),
        "mode": mode,
        "workspace_kind": workspace_kind,
        "user_id": user_id,
        "watchbot_invariant_runs": runs,
    }


def extract_job_id(payload: dict[str, Any]) -> str:
    data = payload.get("data") or {}
    config = data.get("config") or {}
    job_id = str(config.get("id") or data.get("job_id") or payload.get("job_id") or "").strip()
    if not job_id:
        raise RuntimeError("watch-bot create response is missing job_id")
    return job_id


def execute_plan(plan: dict[str, Any], *, timeout_seconds: float) -> dict[str, Any]:
    client = httpx.Client(timeout=timeout_seconds)
    headers = {"X-User-Id": plan["user_id"]}
    executed: list[dict[str, Any]] = []
    try:
        for run in plan.get("watchbot_invariant_runs", []):
            create_response = client.post(run["create_url"], json=run["create_payload"], headers=headers)
            create_response.raise_for_status()
            create_payload = create_response.json()
            job_id = extract_job_id(create_payload)
            stock_code = run["symbols"][0]

            run_now_response = client.post(
                run_now_url(plan["base_url"], plan["workspace_kind"], job_id, plan["mode"]),
                json=run["run_now_payload"],
                headers=headers,
            )
            run_now_response.raise_for_status()
            run_now_payload = run_now_response.json()

            job_detail_response = client.get(
                job_detail_url(plan["base_url"], plan["workspace_kind"], job_id, plan["mode"]),
                headers=headers,
            )
            job_detail_response.raise_for_status()
            job_detail_payload = job_detail_response.json()

            stock_detail_response = client.get(
                stock_detail_url(plan["base_url"], plan["workspace_kind"], job_id, stock_code, plan["mode"]),
                headers=headers,
            )
            stock_detail_response.raise_for_status()
            stock_detail_payload = stock_detail_response.json()

            delete_response = client.delete(
                delete_job_url(plan["base_url"], plan["workspace_kind"], job_id, plan["mode"]),
                headers=headers,
            )
            delete_response.raise_for_status()
            delete_payload = delete_response.json()

            executed.append(
                {
                    "strategy_id": run["strategy_id"],
                    "job_id": job_id,
                    "stock_code": stock_code,
                    "expected_execution_costs": run.get("execution_costs_pct") or {},
                    "create": create_payload,
                    "run_now": run_now_payload,
                    "job_detail": job_detail_payload,
                    "stock_detail": stock_detail_payload,
                    "delete": delete_payload,
                }
            )
    finally:
        client.close()

    return {
        "version": plan.get("version", "unknown"),
        "base_url": plan["base_url"],
        "mode": plan["mode"],
        "workspace_kind": plan["workspace_kind"],
        "user_id": plan["user_id"],
        "executed_runs": executed,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Render or run watch-bot invariant smoke requests from the execution manifest")
    parser.add_argument("--manifest", help="Path to a prebuilt intraday execution manifest JSON")
    parser.add_argument("--matrix", default=str(DEFAULT_MATRIX_PATH), help="Path to the intraday preset matrix JSON")
    parser.add_argument("--templates", default=str(DEFAULT_TEMPLATES_DIR), help="Path to the preset templates directory")
    parser.add_argument("--base-url", default=DEFAULT_BASE_URL, help="Base URL of the API gateway")
    parser.add_argument("--mode", default="prod", help="Trading mode query/body value")
    parser.add_argument("--workspace-kind", default=DEFAULT_WORKSPACE_KIND, choices=["dry-run", "live-order"], help="Watch-bot workspace kind")
    parser.add_argument("--user-id", default=DEFAULT_USER_ID, help="Logical user id header value")
    parser.add_argument("--strategy-id", action="append", default=[], help="Limit to specific strategy_id (repeatable)")
    parser.add_argument("--evaluation-interval-seconds", type=int, default=60, help="Watch-bot evaluation interval")
    parser.add_argument("--quantity-per-trade", type=int, default=1, help="Quantity per trade for smoke jobs")
    parser.add_argument("--position-limit-amount", type=float, default=1_000_000, help="Position limit amount for smoke jobs")
    parser.add_argument("--paper-starting-cash", type=float, default=10_000_000, help="Starting paper cash for smoke jobs")
    parser.add_argument("--execution-provider", default="kis", help="Execution provider for smoke jobs")
    parser.add_argument("--timeout-seconds", type=float, default=30.0, help="HTTP timeout for each request")
    parser.add_argument("--execute", action="store_true", help="Actually create/run/detail/delete the smoke watch-bot jobs")
    parser.add_argument("--output", default="-", help="Output path for rendered plan/result JSON, or '-' for stdout")
    parser.add_argument("--pretty", action="store_true", help="Pretty-print JSON output")
    args = parser.parse_args()

    if args.manifest:
        manifest = load_manifest(Path(args.manifest))
    else:
        manifest = build_manifest(load_matrix(Path(args.matrix)), Path(args.templates))

    strategy_ids = {item.strip() for item in args.strategy_id if item and item.strip()} or None
    plan = build_watchbot_plan(
        manifest,
        base_url=args.base_url,
        mode=args.mode,
        workspace_kind=args.workspace_kind,
        user_id=args.user_id,
        evaluation_interval_seconds=args.evaluation_interval_seconds,
        quantity_per_trade=args.quantity_per_trade,
        position_limit_amount=args.position_limit_amount,
        paper_starting_cash=args.paper_starting_cash,
        execution_provider=args.execution_provider,
        strategy_ids=strategy_ids,
    )

    payload = execute_plan(plan, timeout_seconds=args.timeout_seconds) if args.execute else plan
    output = json.dumps(payload, ensure_ascii=False, indent=2 if args.pretty else None)
    if args.output == "-":
        print(output)
    else:
        Path(args.output).write_text(output + ("\n" if not output.endswith("\n") else ""), encoding="utf-8")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
