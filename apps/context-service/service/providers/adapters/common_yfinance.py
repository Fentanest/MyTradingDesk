"""Context adapters 공용 yfinance 경계와 순수 파싱 헬퍼.

Track 2에서는 kr/us microstructure에 바이트 동일하게 있던 느슨한 int/float 파서를
이 모듈로 수렴했다. TradingAgents의 같은 모양 파서는 서비스 격리 fork라 import하지
않고 계약 테스트로만 맞춘다. 재시도도 yfinance rate-limit 전용만 여기 두며, SEC/CFTC/
Reddit처럼 상태·Retry-After 의미가 다른 백오프는 합치지 않는다.
"""

from __future__ import annotations

from datetime import UTC, datetime
import logging
import time
from typing import Any, Callable

from yfinance.exceptions import YFRateLimitError

logger = logging.getLogger(__name__)


def safe_int(value: Any) -> int:
    """Comma-tolerant number to int; missing/invalid values become zero."""
    if value is None:
        return 0
    try:
        text = str(value).replace(",", "").strip()
        if not text:
            return 0
        return int(float(text))
    except Exception:
        return 0


def safe_float(value: Any) -> float:
    """Comma-tolerant number to float; missing/invalid values become zero."""
    if value is None:
        return 0.0
    try:
        text = str(value).replace(",", "").strip()
        if not text:
            return 0.0
        return float(text)
    except Exception:
        return 0.0


def yf_retry(func: Callable[[], Any], max_retries: int = 3, base_delay: float = 2.0) -> Any:
    for attempt in range(max_retries + 1):
        try:
            return func()
        except YFRateLimitError:
            if attempt >= max_retries:
                raise
            delay = base_delay * (2**attempt)
            logger.warning(
                "Yahoo Finance rate limited, retrying in %.0fs (attempt %s/%s)",
                delay,
                attempt + 1,
                max_retries,
            )
            time.sleep(delay)


# --------------------------------------------------------------------------
# Yahoo 뉴스 항목 파싱 — 시장 중립이라 여기 둔다.
#
# yfinance 의 `.news` 는 스키마가 두 가지다(구형 평면 dict, 신형 `content`
# 중첩) 그리고 링크는 6~10개 후보 키 중 아무 데나 들어온다. 이 파싱은 US/KR
# 어느 쪽 티커든 완전히 동일하므로 `us_news.py` 에 사본을 두면 한쪽만 고쳐져
# 조용히 갈라진다. 실제로 국장 번들에 야후 와이어를 붙이면서 필요해졌다.
# --------------------------------------------------------------------------


def _extract_link_candidate(candidate: Any) -> str:
    if isinstance(candidate, str):
        return candidate.strip()
    if isinstance(candidate, dict):
        for key in ("url", "link", "href", "path"):
            value = candidate.get(key)
            if isinstance(value, str) and value.strip():
                return value.strip()
    return ""


def _resolve_article_link(article: dict[str, Any], content: dict[str, Any]) -> str:
    nested_storyline = content.get("storyline") or {}
    candidates = [
        content.get("canonicalUrl"),
        content.get("clickThroughUrl"),
        content.get("previewUrl"),
        nested_storyline.get("canonicalUrl"),
        nested_storyline.get("clickThroughUrl"),
        article.get("canonicalUrl"),
        article.get("clickThroughUrl"),
        article.get("previewUrl"),
        article.get("link"),
        article.get("url"),
    ]
    for candidate in candidates:
        resolved = _extract_link_candidate(candidate)
        if resolved:
            return resolved
    return ""


def render_published_at(pub_date: datetime | None) -> str:
    if pub_date is None:
        return ""
    return pub_date.astimezone(UTC).strftime("%Y-%m-%d %H:%M UTC")


def extract_article_data(article: dict[str, Any]) -> dict[str, Any]:
    if "content" in article:
        content = article["content"] or {}
        provider = content.get("provider") or {}
        pub_date = None
        pub_date_str = content.get("pubDate", "")
        if pub_date_str:
            try:
                pub_date = datetime.fromisoformat(pub_date_str.replace("Z", "+00:00"))
            except (ValueError, AttributeError):
                pub_date = None
        return {
            "title": content.get("title", "No title"),
            "summary": content.get("summary", ""),
            "publisher": provider.get("displayName", "Unknown"),
            "link": _resolve_article_link(article, content),
            "pub_date": pub_date,
        }
    return {
        "title": article.get("title", "No title"),
        "summary": article.get("summary", ""),
        "publisher": article.get("publisher", "Unknown"),
        "link": article.get("link", ""),
        "pub_date": None,
    }
