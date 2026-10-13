from __future__ import annotations

import logging
import os
from typing import Any

import requests

logger = logging.getLogger(__name__)

# KR 번들 빌드 실측(`scope=bundle & market=kr` 135건): 중앙 13.3s / p90 57.9s /
# p95 66.8s / 최대 104.8s. 종전 기본값 45s 는 그중 27건(20.0%) — 5번에 1번 —
# 을 잘라내고 있었고, 잘린 런은 `except Exception: return None` 때문에
# 아무 흔적도 남기지 않은 채 **빈 컨텍스트로 계속 진행**했다. 180s 는 관측된
# 최대치의 1.7배이며 이 표본에서 초과 0건이다.
DEFAULT_TIMEOUT_SECONDS = 180


def get_context_service_url() -> str:
    return (
        os.environ.get("CONTEXT_SERVICE_URL")
        or "http://context-service:8003"
    ).rstrip("/")


def _context_max_staleness_seconds() -> int:
    """Legacy knob kept for compatibility; TradingAgents now force-refreshes."""
    try:
        return max(0, int(os.environ.get("CONTEXT_SERVICE_MAX_STALENESS_SECONDS", "120")))
    except ValueError:
        return 120


def context_bundle_timeout_seconds() -> int:
    """`CONTEXT_SERVICE_TIMEOUT_SECONDS` 로 덮어쓸 수 있는 번들 페치 타임아웃."""
    raw = os.environ.get("CONTEXT_SERVICE_TIMEOUT_SECONDS")
    if raw is None:
        return DEFAULT_TIMEOUT_SECONDS
    try:
        parsed = int(raw)
    except ValueError:
        logger.warning(
            "CONTEXT_SERVICE_TIMEOUT_SECONDS=%r 를 정수로 읽지 못해 기본값 %ds 를 씁니다.",
            raw,
            DEFAULT_TIMEOUT_SECONDS,
        )
        return DEFAULT_TIMEOUT_SECONDS
    if parsed <= 0:
        logger.warning(
            "CONTEXT_SERVICE_TIMEOUT_SECONDS=%d 는 양수가 아니라 기본값 %ds 를 씁니다.",
            parsed,
            DEFAULT_TIMEOUT_SECONDS,
        )
        return DEFAULT_TIMEOUT_SECONDS
    return parsed


def fetch_context_bundle_with_error(
    ticker: str,
    market_profile: str,
    analysis_date: str,
    timeout: int | None = None,
    scope: str = "bundle",
) -> tuple[dict[str, Any] | None, str | None]:
    """번들과 실패 사유를 함께 돌려준다.

    실패를 조용히 삼키면 데이터 0 인 상태로 전체 그래프가 돌아 수십만 토큰을
    태우고도 "데이터 없음"만 반복하는 보고서가 나온다(실측: llm_calls 10,
    107k 토큰). 호출측이 사유를 보고 중단할 수 있도록 예외를 문자열로 돌려준다.
    """
    market = (market_profile or "us").lower()
    if market not in {"kr", "us"}:
        market = "us"

    effective_timeout = context_bundle_timeout_seconds() if timeout is None else timeout
    url = f"{get_context_service_url()}/api/context/{market}/{ticker}/bundle"

    try:
        response = requests.get(
            url,
            params={
                "analysis_date": analysis_date,
                "scope": scope,
                "force_refresh": "true",
                "consumer": "tradingagents",
                "max_staleness_seconds": _context_max_staleness_seconds(),
            },
            timeout=effective_timeout,
        )
        response.raise_for_status()
        payload = response.json()
    except requests.Timeout:
        reason = (
            f"context-service 번들 요청이 {effective_timeout}초 안에 끝나지 않았습니다 "
            f"({url}). 콜드 캐시 빌드는 100초를 넘길 수 있으니 "
            f"CONTEXT_SERVICE_TIMEOUT_SECONDS 를 올리세요."
        )
        logger.warning(reason)
        return None, reason
    except Exception as exc:  # noqa: BLE001 - 사유를 반드시 남기고 호출측에 넘긴다
        reason = f"context-service 번들 요청 실패 ({url}): {type(exc).__name__}: {exc}"
        logger.warning(reason)
        return None, reason

    if not isinstance(payload, dict):
        reason = (
            f"context-service 가 dict 가 아닌 {type(payload).__name__} 을 반환했습니다 ({url})."
        )
        logger.warning(reason)
        return None, reason

    return payload, None


def fetch_context_bundle(
    ticker: str,
    market_profile: str,
    analysis_date: str,
    timeout: int | None = None,
    scope: str = "bundle",
) -> dict[str, Any] | None:
    bundle, _reason = fetch_context_bundle_with_error(
        ticker=ticker,
        market_profile=market_profile,
        analysis_date=analysis_date,
        timeout=timeout,
        scope=scope,
    )
    return bundle
