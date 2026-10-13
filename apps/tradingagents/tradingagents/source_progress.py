"""User-visible context collection progress contract.

N9-5 conclusion: collection progress is emitted before the first LLM graph node,
and each context-service source group reports success/partial/failure plus the
report impact. Waiting for the final report was rejected because users could spend
tokens without knowing that an input was absent. Tool names were also rejected as
the public source list: the stable groups below are the same vocabulary documented
in ``docs/tradingagents/us-vs-kr-data-source-comparison.md`` and returned by the
context bundle's ``source_status``.
"""

from __future__ import annotations

from typing import Any, Mapping


SOURCE_PROGRESS_CATALOG: tuple[dict[str, str], ...] = (
    {"key": "overview", "label": "종목 개요", "impact": "기본 종목·시장 맥락"},
    {"key": "market", "label": "시장 가격·기술 데이터", "impact": "시장 분석과 가격 근거"},
    {"key": "financials", "label": "재무·기업 공시", "impact": "펀더멘털 분석"},
    {"key": "reports", "label": "리서치·분석 보고서", "impact": "외부 리서치 근거"},
    {"key": "official", "label": "공식 기관 데이터", "impact": "공식 공시·거시 근거"},
    {"key": "news", "label": "기업·시장 뉴스", "impact": "뉴스 분석"},
    {"key": "community", "label": "투자자 커뮤니티", "impact": "심리·커뮤니티 분석"},
)

_CATALOG_BY_KEY = {item["key"]: item for item in SOURCE_PROGRESS_CATALOG}
_SUCCESS_STATUSES = {"ok", "fresh", "success", "present", "complete", "completed"}
_PARTIAL_STATUSES = {"partial", "stale", "degraded"}


def source_catalog_payload() -> list[dict[str, str]]:
    return [dict(item) for item in SOURCE_PROGRESS_CATALOG]


def collection_started_message() -> tuple[str, str]:
    labels = " · ".join(item["label"] for item in SOURCE_PROGRESS_CATALOG)
    return "수집", f"정보 출처를 수집하고 있습니다: {labels}"


def collection_result_messages(
    context_bundle_meta: Mapping[str, Any],
) -> list[tuple[str, str]]:
    source_status = context_bundle_meta.get("source_status") or {}
    messages: list[tuple[str, str]] = []
    for key, raw_status in sorted(source_status.items()):
        status = str(raw_status or "unknown").strip().lower()
        item = _CATALOG_BY_KEY.get(
            str(key),
            {"label": str(key), "impact": f"{key} 기반 분석"},
        )
        if status in _SUCCESS_STATUSES:
            messages.append(("수집", f"○ {item['label']} 수집 완료 ({status})"))
        elif status in _PARTIAL_STATUSES:
            messages.append(
                (
                    "경고",
                    f"△ {item['label']} 부분 수집 ({status}) — 보고서 일부 누락 가능: {item['impact']}.",
                )
            )
        else:
            messages.append(
                (
                    "오류",
                    f"✕ {item['label']} 수집 실패 ({status}) — 보고서 누락 영역: {item['impact']}.",
                )
            )
    return messages


def analysis_started_message() -> tuple[str, str]:
    return "분석", "수집한 정보를 분석 중입니다."
