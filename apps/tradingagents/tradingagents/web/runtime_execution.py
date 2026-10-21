from __future__ import annotations

from datetime import datetime
from typing import Any, Dict, List, Mapping, Optional

from ._runtime_clock import iso_timestamp, utc_now
from .docx_export import DocxSectionSpec


def build_runtime_graph_config(
    request: Dict[str, Any],
    *,
    default_config: Mapping[str, Any],
) -> Dict[str, Any]:
    config = dict(default_config)
    config["max_debate_rounds"] = request["research_depth"]
    config["max_risk_discuss_rounds"] = request["research_depth"]
    config["quick_think_llm"] = request["quick_model"]
    config["deep_think_llm"] = request["deep_model"]
    config["backend_url"] = request.get("backend_url")
    config["llm_provider"] = request["llm_provider"]
    config["google_thinking_level"] = request.get("google_thinking_level")
    config["openai_reasoning_effort"] = request.get("openai_reasoning_effort")
    config["anthropic_effort"] = request.get("anthropic_effort")
    config["output_language"] = request.get("output_language", default_config["output_language"])
    config["checkpoint_enabled"] = bool(request.get("checkpoint_enabled"))
    config["market_profile"] = request.get("market_profile", "auto")
    return config


def summarize_context_bundle(context_bundle: Optional[Dict[str, Any]]) -> Dict[str, Any]:
    if not isinstance(context_bundle, dict):
        return {
            "received": False,
            "status": "missing",
            "summary": "미수신",
            "warning": "context-service bundle을 받지 못해 빈 컨텍스트로 계속 진행합니다.",
            "source_status": {},
            "source_recovery": {},
        }

    raw_source_status = context_bundle.get("source_status") or {}
    source_status = {
        str(key): str(value)
        for key, value in raw_source_status.items()
        if key is not None and value is not None
    }
    source_recovery = {
        str(key): dict(value)
        for key, value in (context_bundle.get("source_recovery") or {}).items()
        if key is not None and isinstance(value, dict)
    }
    status = str(context_bundle.get("status") or "ok")
    warnings = [
        str(item).strip()
        for item in (context_bundle.get("warnings") or [])
        if str(item).strip()
    ]

    status_counts: Dict[str, int] = {}
    for value in source_status.values():
        status_counts[value] = status_counts.get(value, 0) + 1
    source_parts = [f"{label} {count}" for label, count in sorted(status_counts.items())]
    summary_parts = [status]
    if source_parts:
        summary_parts.append(" · ".join(source_parts))
    if warnings:
        summary_parts.append(f"경고 {len(warnings)}개")
    sec_recovery = source_recovery.get("sec") or {}
    if sec_recovery.get("recovery_required"):
        summary_parts.append("SEC 공식 재무 복구 대기")

    warning = None
    if warnings:
        warning = warnings[0]
    elif sec_recovery.get("recovery_required"):
        next_at = sec_recovery.get("next_eligible_at") or "통제 probe 조건 충족 후"
        warning = f"SEC 공식 종목맵·재무가 unavailable 상태입니다. 다음 통제 가능 시각: {next_at}"
    elif status not in {"ok", "empty"}:
        warning = f"context-service bundle 상태가 {status} 입니다."

    return {
        "received": True,
        "status": status,
        "summary": " | ".join(summary_parts),
        "warning": warning,
        "source_status": source_status,
        "source_recovery": source_recovery,
    }


def apply_context_bundle_meta(run: Any, context_bundle_meta: Mapping[str, Any]) -> None:
    with run.lock:
        run.context_bundle_received = bool(context_bundle_meta["received"])
        run.context_bundle_status = context_bundle_meta["status"]
        run.context_bundle_summary = context_bundle_meta["summary"]
        run.context_bundle_warning = context_bundle_meta["warning"]
        run.context_bundle_source_status = dict(context_bundle_meta["source_status"])
        run.context_bundle_recovery = dict(context_bundle_meta.get("source_recovery") or {})


def build_context_bundle_messages(
    context_bundle: Optional[Dict[str, Any]],
    context_bundle_meta: Mapping[str, Any],
) -> List[tuple[str, str]]:
    if context_bundle is None:
        return [
            ("시스템", "context-service bundle을 받지 못했습니다. 이번 실행은 빈 컨텍스트로 계속 진행합니다."),
        ]

    source_status = context_bundle_meta["source_status"]
    if source_status:
        source_status_text = ", ".join(
            f"{name}={status}" for name, status in sorted(source_status.items())
        )
        system_message = f"context-service bundle 수신: {context_bundle_meta['summary']} ({source_status_text})"
    else:
        system_message = f"context-service bundle 수신: {context_bundle_meta['summary']}"

    messages = [("시스템", system_message)]
    warning = context_bundle_meta.get("warning")
    if warning:
        messages.append(("경고", str(warning)))
    return messages


def build_final_individual_updates(final_state: Mapping[str, Any]) -> Dict[str, Any]:
    return {
        "market_analyst": final_state.get("market_report"),
        "sentiment_analyst": final_state.get("sentiment_report"),
        "news_analyst": final_state.get("news_report"),
        "fundamentals_analyst": final_state.get("fundamentals_report"),
        "research_manager": final_state.get("investment_plan"),
        "trader": final_state.get("trader_investment_plan"),
        "portfolio_manager": final_state.get("final_trade_decision"),
    }


def build_final_state_summary_payload(
    final_state: Mapping[str, Any],
    *,
    asset_type: str,
    market_profile: str,
    analysis_date: str,
    signal: str,
    report_manifest_file: str,
    report_manifest: Mapping[str, Any],
    structured_report_file: str,
    canonical_structured_report_file: str,
    structured_report: Mapping[str, Any],
    individual_report_sections: Mapping[str, Any],
    investment_debate_history: Optional[str],
    risk_debate_history: Optional[str],
) -> Dict[str, Any]:
    return {
        "company_of_interest": final_state.get("company_of_interest"),
        "asset_type": asset_type,
        "market_profile": market_profile,
        "trade_date": analysis_date,
        "market_report": final_state.get("market_report"),
        "sentiment_report": final_state.get("sentiment_report"),
        "news_report": final_state.get("news_report"),
        "fundamentals_report": final_state.get("fundamentals_report"),
        "investment_plan": final_state.get("investment_plan"),
        "trader_investment_plan": final_state.get("trader_investment_plan"),
        "final_trade_decision": final_state.get("final_trade_decision"),
        "individual_report_sections": dict(individual_report_sections),
        "investment_debate_history": investment_debate_history,
        "risk_debate_history": risk_debate_history,
        "signal": signal,
        "report_manifest_file": report_manifest_file,
        "report_manifest": dict(report_manifest),
        "structured_report_file": structured_report_file,
        "canonical_structured_report_file": canonical_structured_report_file,
        "structured_report": dict(structured_report),
    }


def apply_final_state_to_run(
    run: Any,
    final_state: Mapping[str, Any],
    *,
    rebuild_grouped_sections_fn: Any,
    ensure_section_docx_files_fn: Any,
    ensure_agent_docx_files_fn: Any,
) -> None:
    with run.lock:
        run.investment_debate_history = (
            final_state.get("investment_debate_state", {}).get("history", "").strip() or run.investment_debate_history
        )
        run.risk_debate_history = (
            final_state.get("risk_debate_state", {}).get("history", "").strip() or run.risk_debate_history
        )
        final_individual_updates = build_final_individual_updates(final_state)
        for agent_key, content in final_individual_updates.items():
            if content:
                run.agent_reports[agent_key] = content
        rebuild_grouped_sections_fn(run)
        ensure_section_docx_files_fn(run)
        ensure_agent_docx_files_fn(run)


def build_docx_sections(
    run: Any,
    *,
    report_section_titles: Mapping[str, str],
) -> List[DocxSectionSpec]:
    return [
        DocxSectionSpec(
            key=section_key,
            title=report_section_titles.get(section_key, section_key),
            markdown_text=run.report_sections.get(section_key) or "",
        )
        for section_key in run.report_sections.keys()
        if run.report_sections.get(section_key)
    ]


def finalize_completed_run(
    run: Any,
    final_state: Mapping[str, Any],
    *,
    signal: str,
    wall_time_summary: str,
    report_file: Any,
    report_docx_file: Any,
    structured_report_file: Any,
    section_docx_files: Mapping[str, Any],
    final_state_log_file: Any,
    rebuild_grouped_sections_fn: Any,
    refresh_report_views_fn: Any,
    now_fn: Any = utc_now,
) -> None:
    with run.lock:
        run.signal = signal
        run.wall_time_summary = wall_time_summary
        run.report_file = str(report_file)
        run.report_docx_file = str(report_docx_file) if report_docx_file else None
        run.structured_report_file = str(structured_report_file)
        run.section_docx_files = {key: str(path) for key, path in section_docx_files.items()}
        run.final_state_log_file = str(final_state_log_file)
        run.final_decision_markdown = final_state.get("final_trade_decision")
        run.status = "completed"
        run.completed_at = iso_timestamp(now_fn())
        for agent in run.agent_status:
            run.agent_status[agent] = "completed"
        rebuild_grouped_sections_fn(run)
        refresh_report_views_fn(run)
        timestamp = iso_timestamp(now_fn())
        run.messages.append(
            {
                "timestamp": timestamp,
                "type": "시스템",
                "content": f"{run.request['analysis_date']} 분석을 완료했습니다. ({signal})",
            }
        )
        run.messages.append(
            {
                "timestamp": timestamp,
                "type": "시스템",
                "content": wall_time_summary,
            }
        )
