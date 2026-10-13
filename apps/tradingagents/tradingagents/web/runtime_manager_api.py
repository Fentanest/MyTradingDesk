from __future__ import annotations

from datetime import datetime
import json
import os
from pathlib import Path
import shutil
from typing import Any, Callable, Dict, Iterable, Mapping, MutableMapping, MutableSequence, Optional
from ._market_clock import market_today_iso
from tradingagents.source_progress import source_catalog_payload


def build_manager_meta(
    *,
    provider_options: Iterable[Mapping[str, Any]],
    provider_api_key_env: Mapping[str, str],
    analyst_options: list[Dict[str, Any]],
    research_depth_options: list[Dict[str, Any]],
    output_language_options: list[Dict[str, Any]],
    default_config: Mapping[str, Any],
    queue_length: int,
    build_model_options_fn: Callable[[str, str], list[Dict[str, str]]],
    get_api_key_env_fn: Callable[[str], Optional[str]],
    fetch_announcements_fn: Callable[[], Any],
    environ: Optional[Mapping[str, str]] = None,
    now_fn: Callable[[], datetime] = datetime.now,
) -> Dict[str, Any]:
    env = environ or os.environ
    providers = []
    for item in provider_options:
        provider = item["provider"]
        backend_url = item["backend_url"]
        if provider == "ollama":
            backend_url = env.get("OLLAMA_BASE_URL") or "http://localhost:11434/v1"
        providers.append(
            {
                "label": item["label"],
                "provider": provider,
                "backend_url": backend_url,
                "env_var": get_api_key_env_fn(provider),
                "models": {
                    "quick": build_model_options_fn(provider, "quick"),
                    "deep": build_model_options_fn(provider, "deep"),
                },
            }
        )

    env_status = {env_var: bool(env.get(env_var)) for env_var in provider_api_key_env.values() if env_var}
    for env_var in (
        "OPENDART_API_KEY",
        "KRX_OPENAPI_KEY",
        "BOK_ECOS_API_KEY",
        "FRED_API_KEY",
        "OLLAMA_BASE_URL",
    ):
        env_status[env_var] = bool(env.get(env_var))

    return {
        "providers": providers,
        "analysts": analyst_options,
        "research_depth_options": research_depth_options,
        "output_languages": output_language_options,
        "market_profiles": [
            {"label": "자동", "value": "auto"},
            {"label": "미국장", "value": "us"},
            {"label": "국장", "value": "kr"},
        ],
        "defaults": {
            # 폼 기본값이자 **날짜 입력의 max**(`8507514f`). 국장 축으로 고정한다 —
            # KST 는 ET 보다 앞서므로 max 로 두면 두 시장의 유효 날짜를 모두 고를 수
            # 있다. ET 로 좁히면 국장 사용자가 오늘을 못 고른다(`_market_clock` 주석).
            # 종전 `now_fn()` 은 naive 라 컨테이너 TZ 를 탔다.
            "analysis_date": market_today_iso("kr"),
            "research_depth": 3,
            "output_language": default_config["output_language"],
            "market_profile": env.get("TRADINGAGENTS_MARKET_PROFILE", "auto"),
            "checkpoint_enabled": bool(default_config["checkpoint_enabled"]),
        },
        "env_status": env_status,
        "announcements": fetch_announcements_fn(),
        "queue_length": queue_length,
        "source_catalog": source_catalog_payload(),
    }


def resolve_structured_report_payload(
    run: Any,
    *,
    saved_report_dir_for_run_fn: Callable[[Any], Optional[Path]],
    load_structured_report_fn: Callable[[Path], Optional[Dict[str, Any]]],
) -> Optional[Dict[str, Any]]:
    report_dir = saved_report_dir_for_run_fn(run)
    if report_dir is not None:
        payload = load_structured_report_fn(report_dir)
        if payload is not None:
            return payload
    if run.structured_report_file:
        path = Path(run.structured_report_file)
        if path.exists():
            try:
                return json.loads(path.read_text(encoding="utf-8"))
            except Exception:
                return None
    return None


def build_report_lookup_results(
    ticker: str,
    runs: Iterable[Any],
    *,
    analysis_date: Optional[str],
    limit: int,
    ticker_aliases_fn: Callable[[str], Iterable[str]],
    manifest_for_run_fn: Callable[[Any], Dict[str, Any]],
    structured_report_for_run_fn: Callable[[Any], Optional[Dict[str, Any]]],
) -> Dict[str, Any]:
    requested_aliases = set(ticker_aliases_fn(ticker))
    if not requested_aliases:
        raise ValueError("ticker query is required")

    items: list[Dict[str, Any]] = []
    for run in runs:
        if run.status != "completed":
            continue
        run_analysis_date = str(run.request.get("analysis_date") or "").strip()
        if analysis_date and run_analysis_date != analysis_date:
            continue

        manifest = manifest_for_run_fn(run)
        manifest_aliases = set(manifest.get("ticker_aliases") or [])
        if requested_aliases.isdisjoint(manifest_aliases):
            continue
        structured_report = structured_report_for_run_fn(run) or {}

        report_file = Path(run.report_file) if run.report_file else None
        report_docx_file = Path(run.report_docx_file) if run.report_docx_file else None
        items.append(
            {
                "run_id": run.run_id,
                "ticker": manifest.get("ticker") or run.request.get("ticker") or run.ticker,
                "ticker_aliases": sorted(manifest_aliases),
                "analysis_date": manifest.get("analysis_date") or run_analysis_date,
                "created_at": run.created_at,
                "completed_at": run.completed_at,
                "signal": manifest.get("signal") or run.signal,
                "market_profile": manifest.get("market_profile") or run.market_profile,
                "report_available": bool(report_file and report_file.exists()),
                "report_docx_available": bool(report_docx_file and report_docx_file.exists()),
                "structured_report_available": bool(structured_report),
                "research_plan": manifest.get("research_plan") or {},
                "trade_plan": manifest.get("trade_plan") or {},
                "thesis": structured_report.get("thesis") or {},
                "risk": structured_report.get("risk") or {},
                "sources": structured_report.get("sources") or {},
                "structured_trade_plan": structured_report.get("trade_plan") or {},
                "variables": manifest.get("variables") or {},
            }
        )

    items.sort(
        key=lambda item: item.get("completed_at") or item.get("created_at") or "",
        reverse=True,
    )
    limited_items = items[: max(1, limit)]
    return {
        "query": {
            "ticker": ticker,
            "analysis_date": analysis_date,
        },
        "count": len(limited_items),
        "items": limited_items,
    }


def clear_saved_reports_state(
    *,
    results_root: Path,
    runs: MutableMapping[str, Any],
    queue: MutableSequence[str],
) -> Dict[str, int]:
    by_date_dir = results_root / "by_date"
    structured_dir = results_root / "structured"

    active = any(run.status in {"queued", "running"} for run in runs.values())
    if active:
        raise RuntimeError("Cannot clear saved reports while a run is queued or running.")

    cleared_runs = len(list(by_date_dir.glob("**/run_state.json"))) if by_date_dir.exists() else 0
    cleared_structured_reports = len(list(structured_dir.glob("**/*.json"))) if structured_dir.exists() else 0

    removed_roots = 0
    if by_date_dir.exists():
        shutil.rmtree(by_date_dir)
        removed_roots += 1
    if structured_dir.exists():
        shutil.rmtree(structured_dir)
        removed_roots += 1

    runs.clear()
    queue.clear()

    return {
        "cleared_runs": cleared_runs,
        "cleared_structured_reports": cleared_structured_reports,
        "removed_roots": removed_roots,
    }
