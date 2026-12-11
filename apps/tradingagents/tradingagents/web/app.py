"""TradingAgents runtime API, including non-authoritative Alpha quota status.

The UI reaches every runtime endpoint through the Go Gateway; a direct browser
route to the internal ``/agents`` mount was rejected.

V4 accepts only strict credential-free run/watch DTOs. Request-scoped provider
keys and permissive extra fields were rejected because they reopened the
browser-to-runtime plaintext credential path.

F-4 exposes the runtime API documentation under the MyTradingDesk product name.
TradingAgents remains the analysis-engine feature name; presenting its web
runtime as a separate application brand was rejected.
"""

from __future__ import annotations

import os
import threading
from pathlib import Path
from typing import Any

from fastapi import FastAPI, HTTPException
from fastapi.responses import FileResponse, HTMLResponse
from markdown import markdown
from pydantic import BaseModel, ConfigDict, Field

from tradingagents import default_config as _default_config
from tradingagents.credential_observability import credential_status
from tradingagents.dataflows.alpha_vantage_transport import (
    alpha_vantage_quota_status,
    validate_alpha_vantage_credential,
)
from tradingagents.dataflows.opendart import validate_opendart_credential
from tradingagents.dataflows.stocktwits import fetch_stocktwits_payload
from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.net_egress import install_ipv4_only

from .http_errors import install_error_handlers
from .runtime import TradingAgentsWebManager
from .runtime_control_service import ClientRequestConflict
from .watch_bot_bridge import (
    TradePlanInputError,
    WatchBotBridgeError,
    create_watch_bot_jobs,
)
from .watch_job_intents import WatchJobIntentStore


class RunCreateRequest(BaseModel):
    model_config = ConfigDict(extra="forbid")

    ticker: str
    client_request_id: str | None = Field(default=None, min_length=1, max_length=128)
    analysis_date: str
    analysts: list[str] = Field(default_factory=lambda: ["market", "social", "news", "fundamentals"])
    research_depth: int = 3
    llm_provider: str
    backend_url: str | None = None
    quick_model: str
    deep_model: str
    market_profile: str = "auto"
    output_language: str = DEFAULT_CONFIG["output_language"]
    checkpoint_enabled: bool = bool(DEFAULT_CONFIG["checkpoint_enabled"])
    clear_checkpoints: bool = False
    ollama_base_url: str | None = None
    google_thinking_level: str | None = None
    openai_reasoning_effort: str | None = None
    anthropic_effort: str | None = None


class WatchJobCreateRequest(BaseModel):
    """테마 D2 Unit3 — 리포트→감시봇 잡 생성 요청."""

    model_config = ConfigDict(extra="forbid")

    # "dry"(검증, 자동 시작) / "live"(실주문, 비활성 생성) — 하나 이상.
    targets: list[str] = Field(default_factory=lambda: ["dry"])
    execution_provider: str = "kis"
    quantity_per_trade: int = Field(default=1, ge=1)
    # A retry after a lost response reuses this key and receives the first result.
    client_request_id: str | None = Field(default=None, min_length=1, max_length=128)


# Go Gateway가 내부에서 호출하는 API 접두사(`/agents`). 비면 루트에서 돈다.
# 외부 `/agents`는 web-gateway가 React 보드로 이동시키므로 UI 경로가 아니다.
BASE_PATH = os.environ.get("WEB_BASE_PATH", "").rstrip("/")

# The deployed runtime has no IPv6 path; unanswered AAAA lookups must not be
# issued by requests/urllib.request/yfinance.
install_ipv4_only()

app = FastAPI(title="MyTradingDesk TradingAgents API", version="0.3.0")
install_error_handlers(app)
manager = TradingAgentsWebManager()


@app.get("/")
def service_root() -> dict[str, str]:
    """2999는 실행 API 전용이다. 사용자 UI는 React 보드로 승격됐다."""
    return {
        "service": "tradingagents-runtime",
        "status": "ok",
        "ui": "/trading/markets/agents",
    }


# Track 12: the runtime can accept work once its process-local manager exists.
# Provider API availability is request-specific and was rejected as a global
# readiness dependency; API Gateway owns the hard service aggregation.
@app.get("/health/live")
def health_live() -> dict[str, str]:
    return {"status": "live", "service": "tradingagents-runtime"}


@app.get("/health/ready")
def health_ready() -> dict[str, str]:
    return {"status": "ready", "service": "tradingagents-runtime"}


@app.get("/health")
def health() -> dict[str, str]:
    return {"status": "ok"}


@app.get("/api/meta")
def api_meta() -> dict[str, Any]:
    return manager.get_meta()


@app.get("/api/alpha-vantage/quota")
def api_alpha_vantage_quota() -> dict[str, Any]:
    """Return local observations only; Alpha Vantage exposes no remaining field."""
    return alpha_vantage_quota_status()


@app.get("/api/credentials/status")
def api_credential_status() -> dict[str, Any]:
    """Owner-sanitized status only; performs no provider calls."""
    return credential_status()


@app.post("/api/credentials/{credential_id}/validate")
def api_validate_credential(credential_id: str) -> dict[str, str]:
    """Run one fixed read-only probe after gateway operator authorization."""
    credential_id = credential_id.strip().lower()
    probes = {
        "alpha-vantage": validate_alpha_vantage_credential,
        "opendart-tradingagents": validate_opendart_credential,
    }
    probe = probes.get(credential_id)
    if probe is None:
        raise HTTPException(status_code=404, detail="Unknown credential")
    try:
        probe()
    except Exception as exc:
        raise HTTPException(status_code=503, detail="Credential validation failed") from exc
    return {"credential_id": credential_id, "result_class": "success"}


@app.get("/api/runs")
def api_runs() -> list[dict[str, Any]]:
    return manager.list_runs()


@app.post("/api/runs", status_code=202)
def api_create_run(payload: RunCreateRequest) -> dict[str, str]:
    try:
        run_id = manager.submit_run(payload.model_dump())
    except ClientRequestConflict as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    if payload.client_request_id is not None:
        return {"run_id": run_id, "status": manager.get_run(run_id)["status"]}
    return {"run_id": run_id}


@app.get("/api/runs/{run_id}")
def api_run_detail(run_id: str) -> dict[str, Any]:
    try:
        return manager.get_run(run_id)
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="Run not found") from exc


@app.post("/api/runs/{run_id}/cancel")
def api_cancel_run(run_id: str) -> dict[str, Any]:
    result = manager.cancel_run(run_id)
    if not result.get("ok"):
        reason = result.get("reason", "")
        if reason == "not_found":
            raise HTTPException(status_code=404, detail="Run not found")
        raise HTTPException(status_code=409, detail=reason)
    return result


@app.post("/api/runs/{run_id}/requeue")
def api_requeue_run(run_id: str) -> dict[str, Any]:
    result = manager.requeue_run(run_id)
    if not result.get("ok"):
        reason = result.get("reason", "")
        if reason == "not_found":
            raise HTTPException(status_code=404, detail="Run not found")
        raise HTTPException(status_code=409, detail=reason)
    return result


@app.get("/api/runs/{run_id}/report")
def api_run_report(run_id: str):
    report_file = manager.get_report_file(run_id)
    if report_file is None or not report_file.exists():
        raise HTTPException(status_code=404, detail="Report not available")
    return FileResponse(report_file, filename=report_file.name, media_type="text/markdown")


@app.get("/api/runs/{run_id}/report/html", response_class=HTMLResponse)
def api_run_report_html(run_id: str) -> HTMLResponse:
    report_file = manager.get_report_file(run_id)
    if report_file is None or not report_file.exists():
        raise HTTPException(status_code=404, detail="Report not available")
    markdown_text = report_file.read_text(encoding="utf-8")
    body_html = markdown(markdown_text, extensions=["tables", "fenced_code"])
    return HTMLResponse(
        content=(
            "<!doctype html><html lang='ko'><head><meta charset='utf-8'>"
            f"<title>{report_file.name}</title>"
            "<meta name='viewport' content='width=device-width, initial-scale=1'>"
            "<style>"
            "body{margin:0;background:#f8fafc;color:#0f172a;font-family:system-ui,sans-serif;}"
            "main{max-width:960px;margin:0 auto;padding:40px 24px 80px;line-height:1.7;}"
            "article{background:#fff;border:1px solid #e2e8f0;border-radius:24px;padding:32px;box-shadow:0 10px 30px rgba(15,23,42,.06);}"
            "h1,h2,h3{line-height:1.25;}code,pre{background:#f1f5f9;border-radius:12px;}pre{padding:16px;overflow:auto;}"
            "table{border-collapse:collapse;width:100%;margin:24px 0;}th,td{border:1px solid #cbd5e1;padding:10px;text-align:left;}"
            "a{color:#0f766e;}blockquote{margin:0;padding:0 16px;border-left:4px solid #94a3b8;color:#334155;}"
            "</style></head><body><main><article>"
            f"{body_html}</article></main></body></html>"
        )
    )


@app.get("/api/runs/{run_id}/report/docx")
def api_run_report_docx(run_id: str):
    report_file = manager.get_report_docx_file(run_id)
    if report_file is None or not report_file.exists():
        raise HTTPException(status_code=404, detail="Word report not available")
    return FileResponse(
        report_file,
        filename=report_file.name,
        media_type="application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    )


@app.get("/api/runs/{run_id}/report/structured")
def api_run_report_structured(run_id: str) -> dict[str, Any]:
    payload = manager.get_structured_report(run_id)
    if payload is None:
        raise HTTPException(status_code=404, detail="Structured report not available")
    return payload


# Durable 24h results by (run_id, client_request_id); creation is serialized.
_watch_job_lock = threading.Lock()


def _watch_job_intents_root() -> Path:
    return Path(_default_config.DEFAULT_CONFIG["results_dir"])


_watch_job_intents = WatchJobIntentStore(_watch_job_intents_root)


def _all_watch_job_results_ok(response: dict[str, Any]) -> bool:
    results = response.get("results")
    return (
        isinstance(results, list)
        and len(results) > 0
        and all(isinstance(item, dict) and item.get("ok") is True for item in results)
    )


@app.post("/api/runs/{run_id}/watch-job")
def api_run_create_watch_job(run_id: str, payload: WatchJobCreateRequest) -> dict[str, Any]:
    if payload.client_request_id is None:
        return _create_watch_job(run_id, payload)
    client_request_id = payload.client_request_id.strip()
    if not client_request_id or len(client_request_id) > 128:
        raise HTTPException(
            status_code=422,
            detail="client_request_id must be 1 to 128 non-blank characters",
        )
    inputs = payload.model_dump(exclude={"client_request_id"})
    with _watch_job_lock:
        previous = _watch_job_intents.get(run_id, client_request_id)
        if previous is not None:
            if previous.get("inputs") != inputs:
                raise HTTPException(
                    status_code=409,
                    detail="client_request_id already used with different inputs",
                )
            return previous["response"]
        response = _create_watch_job(
            run_id,
            payload,
            client_request_id=client_request_id,
        )
        if _all_watch_job_results_ok(response):
            _watch_job_intents.put(
                run_id,
                client_request_id,
                inputs=inputs,
                response=response,
            )
        return response


def _create_watch_job(
    run_id: str,
    payload: WatchJobCreateRequest,
    *,
    client_request_id: str | None = None,
) -> dict[str, Any]:
    """테마 D2 Unit3 — 리포트 트레이드플랜으로 감시봇(watch-bot) 잡 생성.

    리포트의 진입가/손절/목표가를 읽어 "진입가 지정가 진입 + 보호 스톱/익절" 잡을
    dry(자동 시작)·live(비활성, 검토 후 시작) 워크스페이스에 만든다.
    """
    report = manager.get_structured_report(run_id)
    if report is None:
        raise HTTPException(status_code=404, detail="Structured report not available")
    targets = [t for t in payload.targets if t in ("dry", "live")]
    if not targets:
        raise HTTPException(status_code=400, detail="targets must include 'dry' and/or 'live'")
    create_kwargs: dict[str, Any] = {
        "targets": targets,
        "execution_provider": payload.execution_provider or "kis",
        "quantity_per_trade": payload.quantity_per_trade,
    }
    if client_request_id is not None:
        create_kwargs["client_request_id"] = client_request_id
        create_kwargs["run_id"] = run_id
    try:
        results = create_watch_bot_jobs(report, **create_kwargs)
    except TradePlanInputError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except WatchBotBridgeError as exc:
        raise HTTPException(status_code=502, detail=str(exc)) from exc
    return {"status": "success", "run_id": run_id, "results": results}


@app.get("/api/runs/{run_id}/report/sections/{section_key}/docx")
def api_run_section_report_docx(run_id: str, section_key: str):
    report_file = manager.get_section_docx_file(run_id, section_key)
    if report_file is None or not report_file.exists():
        raise HTTPException(status_code=404, detail="Section Word report not available")
    return FileResponse(
        report_file,
        filename=report_file.name,
        media_type="application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    )


@app.get("/api/runs/{run_id}/report/agents/{agent_key}/docx")
def api_run_agent_report_docx(run_id: str, agent_key: str):
    report_file = manager.get_agent_docx_file(run_id, agent_key)
    if report_file is None or not report_file.exists():
        raise HTTPException(status_code=404, detail="Agent Word report not available")
    return FileResponse(
        report_file,
        filename=report_file.name,
        media_type="application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    )


@app.post("/api/checkpoints/clear")
def api_clear_checkpoints() -> dict[str, Any]:
    try:
        count = manager.clear_checkpoints()
    except RuntimeError as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    return {"cleared": count}


@app.post("/api/reports/clear")
def api_clear_saved_reports() -> dict[str, Any]:
    try:
        return manager.clear_saved_reports()
    except RuntimeError as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc


@app.get("/api/reports/lookup")
def api_report_lookup(
    ticker: str,
    analysis_date: str | None = None,
    limit: int = 5,
) -> dict[str, Any]:
    try:
        return manager.lookup_reports(ticker, analysis_date=analysis_date, limit=limit)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc


@app.get("/api/social/stocktwits/{ticker}")
def api_stocktwits_stream(ticker: str) -> dict[str, Any]:
    symbol = ticker.upper().strip()
    if not symbol:
        raise HTTPException(status_code=400, detail="ticker required")
    try:
        return fetch_stocktwits_payload(symbol)
    except Exception as exc:
        raise HTTPException(status_code=502, detail=f"Stocktwits fetch failed: {exc}") from exc


# Gateway 내부 프록시 계약이 `/agents/api/...`를 사용하므로 API 앱을 같은
# 접두사에 마운트한다. 이 접두사는 사용자 UI 경로가 아니며 외부 `/agents`는
# web-gateway가 React 실행 보드로 이동시킨다.
if BASE_PATH:
    _gateway_app = FastAPI(
        title="MyTradingDesk TradingAgents API (gateway)", version="0.3.0"
    )
    install_error_handlers(_gateway_app)
    _gateway_app.mount(BASE_PATH, app)
    asgi_app = _gateway_app
else:
    asgi_app = app


def main() -> None:
    import uvicorn

    host = os.environ.get("TRADINGAGENTS_WEB_HOST", "0.0.0.0")
    port = int(os.environ.get("PORT", "2999"))
    uvicorn.run("tradingagents.web.app:asgi_app", host=host, port=port, reload=False)
