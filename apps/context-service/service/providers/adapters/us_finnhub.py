"""Finnhub 무료 주식 보조 데이터 어댑터.

인증/HTTP/한도 오류를 한 곳에서 분류해 실제 빈 결과와 구분한다.
"""

from __future__ import annotations

import os
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime, timedelta
from typing import Any, Callable

import requests

from ...credential_observability import record_credential_observation
from ._clock import et_now
from .finnhub_cache import FinnhubRawResponse, fetch_finnhub_raw

_BASE_URL = "https://finnhub.io/api/v1"
_TIMEOUT_SECONDS = 12.0


class FinnhubError(RuntimeError):
    pass


class FinnhubPlanError(FinnhubError):
    pass


class FinnhubRateLimitError(FinnhubError):
    pass


class FinnhubRequestError(FinnhubError):
    pass


def validate_finnhub_credential() -> None:
    """Perform the fixed read-only operator probe through the real transport."""
    payload = _request_payload("/quote", {"symbol": "AAPL"})
    if not isinstance(payload, dict):
        raise FinnhubError("Finnhub validation payload is invalid")


def _api_key() -> str:
    key = os.getenv("FINNHUB_API_KEY", "").strip()
    if not key:
        raise FinnhubError("FINNHUB_API_KEY is not configured")
    return key


def _request_payload(path: str, params: dict[str, Any]) -> Any:
    try:
        response = requests.get(
            f"{_BASE_URL}{path}",
            params={**params, "token": _api_key()},
            timeout=_TIMEOUT_SECONDS,
        )
        if response.status_code == 403:
            record_credential_observation("finnhub", "business", "plan_failure")
            raise FinnhubPlanError(f"Finnhub plan does not allow {path} (HTTP 403)")
        if response.status_code == 429:
            record_credential_observation("finnhub", "business", "rate_limit_failure")
            raise FinnhubRateLimitError(f"Finnhub rate limit reached for {path} (HTTP 429)")
        response.raise_for_status()
        payload = response.json()
    except (FinnhubPlanError, FinnhubRateLimitError):
        raise
    except requests.RequestException as exc:
        record_credential_observation("finnhub", "business", "transport_failure")
        # requests 예외 문자열은 query 전체를 포함할 수 있어 token이 렌더·로그로
        # 샌다. 원 예외를 체인하면 traceback에 다시 나타나므로 안전한 타입명과
        # 내부 endpoint만 남기고 context도 명시적으로 끊는다.
        raise FinnhubRequestError(
            f"Finnhub request failed for {path} ({type(exc).__name__})"
        ) from None
    if isinstance(payload, dict) and payload.get("error"):
        message = str(payload["error"])
        if "limit" in message.lower():
            record_credential_observation("finnhub", "business", "rate_limit_failure")
            raise FinnhubRateLimitError(message)
        record_credential_observation("finnhub", "business", "provider_failure")
        raise FinnhubError(message)
    record_credential_observation("finnhub", "business", "success")
    return payload


def _get(
    path: str,
    params: dict[str, Any],
    *,
    force_refresh: bool = False,
) -> FinnhubRawResponse:
    return fetch_finnhub_raw(
        path,
        params,
        lambda: _request_payload(path, params),
        force_refresh=force_refresh,
    )


def _payload(value: Any) -> Any:
    return value.payload if isinstance(value, FinnhubRawResponse) else value


def _source_lines(values: dict[str, Any]) -> list[str]:
    responses = [value for value in values.values() if isinstance(value, FinnhubRawResponse)]
    if not responses:
        return []
    oldest = min(response.fetched_at for response in responses)
    lines = [f"- 수집 시각: {oldest}"]
    stale = sorted(response.endpoint for response in responses if response.stale)
    if stale:
        lines.append(f"- 캐시 상태: stale fallback ({', '.join(stale)})")
    return lines


def _date_window(curr_date: str | None, days: int = 365) -> tuple[str, str]:
    end = datetime.strptime(curr_date, "%Y-%m-%d") if curr_date else et_now()
    return (end - timedelta(days=days)).strftime("%Y-%m-%d"), end.strftime("%Y-%m-%d")


def _rows(payload: Any) -> list[dict[str, Any]]:
    payload = _payload(payload)
    if isinstance(payload, list):
        return [row for row in payload if isinstance(row, dict)]
    if isinstance(payload, dict):
        for key in ("data", "transactions", "earnings", "recommendation"):
            value = payload.get(key)
            if isinstance(value, list):
                return [row for row in value if isinstance(row, dict)]
    return []


def _render_rows(title: str, rows: list[dict[str, Any]], fields: tuple[str, ...], limit: int) -> list[str]:
    lines = [f"### {title}"]
    if not rows:
        return lines + ["- 상태: 조회 성공, 해당 기간 자료 없음", ""]
    for row in rows[:limit]:
        values = [f"{field}={row.get(field)}" for field in fields if row.get(field) not in (None, "")]
        lines.append(f"- {' | '.join(values) if values else str(row)[:300]}")
    lines.append("")
    return lines


def _fetch_many(requests_by_name: dict[str, Callable[[], Any]]) -> tuple[dict[str, Any], dict[str, Exception]]:
    values: dict[str, Any] = {}
    errors: dict[str, Exception] = {}
    with ThreadPoolExecutor(max_workers=min(8, len(requests_by_name))) as executor:
        futures = {name: executor.submit(loader) for name, loader in requests_by_name.items()}
        for name, future in futures.items():
            try:
                values[name] = future.result()
            except Exception as exc:  # 소스별 실패를 그대로 렌더링한다.
                errors[name] = exc
    return values, errors


def fetch_insider_activity(ticker: str, curr_date: str | None = None, *, limit: int = 12) -> str:
    start, end = _date_window(curr_date)
    symbol = ticker.upper()
    values, errors = _fetch_many(
        {
            "transactions": lambda: _get("/stock/insider-transactions", {"symbol": symbol, "from": start, "to": end}),
            "sentiment": lambda: _get("/stock/insider-sentiment", {"symbol": symbol, "from": start, "to": end}),
        }
    )
    lines = [f"## Finnhub 내부자 활동 — {symbol}", f"- 기간: {start} ~ {end}", *_source_lines(values), ""]
    if "transactions" in errors:
        lines += ["### 내부자 거래", f"- 상태: unavailable ({errors['transactions']})", ""]
    else:
        lines += _render_rows(
            "내부자 거래",
            _rows(values.get("transactions")),
            ("transactionDate", "name", "share", "change", "transactionPrice", "transactionCode"),
            limit,
        )
    if "sentiment" in errors:
        lines += ["### 내부자 심리", f"- 상태: unavailable ({errors['sentiment']})", ""]
    else:
        lines += _render_rows(
            "내부자 심리",
            _rows(values.get("sentiment")),
            ("year", "month", "mspr", "change"),
            limit,
        )
    return "\n".join(lines).strip()


def fetch_alt_data(ticker: str, curr_date: str | None = None, *, limit: int = 6) -> str:
    start, end = _date_window(curr_date)
    symbol = ticker.upper()
    specs: dict[str, tuple[str, dict[str, Any], tuple[str, ...]]] = {
        "로비 지출": ("/stock/lobbying", {"symbol": symbol, "from": start, "to": end}, ("year", "quarter", "amount", "name")),
        "미 정부 계약": ("/stock/usa-spending", {"symbol": symbol, "from": start, "to": end}, ("awardDate", "amount", "recipientName", "description")),
        "USPTO 특허": ("/stock/uspto-patent", {"symbol": symbol, "from": start, "to": end}, ("filingDate", "publicationDate", "patentNumber", "title")),
        "H-1B 신청": ("/stock/visa-application", {"symbol": symbol, "from": start, "to": end}, ("year", "quarter", "visaClass", "totalApplications")),
        "FDA 자문위 일정": ("/fda-advisory-committee-calendar", {"from": start, "to": end}, ("date", "symbol", "eventDescription")),
    }
    values, errors = _fetch_many(
        {title: (lambda path=path, params=params: _get(path, params)) for title, (path, params, _fields) in specs.items()}
    )
    lines = [f"## Finnhub 대체 데이터 — {symbol}", f"- 기간: {start} ~ {end}", *_source_lines(values), ""]
    for title, (_path, _params, fields) in specs.items():
        if title in errors:
            lines += [f"### {title}", f"- 상태: unavailable ({errors[title]})", ""]
            continue
        rows = _rows(values.get(title))
        if title == "FDA 자문위 일정":
            rows = [row for row in rows if str(row.get("symbol") or "").upper() == symbol]
        lines += _render_rows(title, rows, fields, limit)
    return "\n".join(lines).strip()


def get_finnhub_broker_reports(ticker: str, curr_date: str | None = None, *, limit: int = 4) -> str:
    del curr_date
    symbol = ticker.upper()
    values, errors = _fetch_many(
        {
            "recommendation": lambda: _get("/stock/recommendation", {"symbol": symbol}),
            "earnings": lambda: _get("/stock/earnings", {"symbol": symbol, "limit": limit}),
        }
    )
    lines = [f"## Finnhub 애널리스트 추천·실적 서프라이즈 — {symbol}", *_source_lines(values), ""]
    if "recommendation" in errors:
        lines += ["### 추천 추이", f"- 상태: unavailable ({errors['recommendation']})", ""]
    else:
        lines += _render_rows(
            "추천 추이",
            _rows(values.get("recommendation")),
            ("period", "strongBuy", "buy", "hold", "sell", "strongSell"),
            limit,
        )
    if "earnings" in errors:
        lines += ["### 최근 실적 서프라이즈", f"- 상태: unavailable ({errors['earnings']})", ""]
    else:
        lines += _render_rows(
            "최근 실적 서프라이즈",
            _rows(values.get("earnings")),
            ("period", "actual", "estimate", "surprise", "surprisePercent"),
            limit,
        )
    return "\n".join(lines).strip()


def get_finnhub_company_overview(
    ticker: str,
    curr_date: str | None = None,
    *,
    max_fields: int | None = None,
) -> str:
    del curr_date
    symbol = ticker.upper()
    values, errors = _fetch_many(
        {
            "profile": lambda: _get("/stock/profile2", {"symbol": symbol}),
            "metric": lambda: _get("/stock/metric", {"symbol": symbol, "metric": "all"}),
        }
    )
    if len(errors) == 2:
        return f"<Finnhub company overview unavailable for {symbol}: {errors}>"
    raw_profile = _payload(values.get("profile"))
    raw_metric = _payload(values.get("metric"))
    profile = raw_profile if isinstance(raw_profile, dict) else {}
    metric_payload = raw_metric if isinstance(raw_metric, dict) else {}
    metric = metric_payload.get("metric") if isinstance(metric_payload.get("metric"), dict) else {}
    fields = [
        ("Name", profile.get("name")),
        ("Exchange", profile.get("exchange")),
        ("Industry", profile.get("finnhubIndustry")),
        ("Market Cap", profile.get("marketCapitalization")),
        ("Shares Outstanding", profile.get("shareOutstanding")),
        ("IPO", profile.get("ipo")),
        ("Country", profile.get("country")),
        ("Currency", profile.get("currency")),
        ("52 Week High", metric.get("52WeekHigh")),
        ("52 Week Low", metric.get("52WeekLow")),
        ("PE Ratio (TTM)", metric.get("peTTM")),
        ("PB Ratio", metric.get("pbAnnual")),
        ("Beta", metric.get("beta")),
        ("Revenue Growth (TTM YoY)", metric.get("revenueGrowthTTMYoy")),
        ("Net Margin (TTM)", metric.get("netProfitMarginTTM")),
        ("Current Ratio", metric.get("currentRatioAnnual")),
    ]
    if max_fields and max_fields > 0:
        fields = fields[:max_fields]
    lines = [f"- {label}: {value}" for label, value in fields if value not in (None, "")]
    source_lines = ["- Source: Finnhub profile2 + metric", *_source_lines(values)]
    return f"## Company overview for {symbol}\n" + "\n".join([*source_lines, *lines])


def get_finnhub_metric(ticker: str) -> dict[str, Any]:
    payload = _payload(_get("/stock/metric", {"symbol": ticker.upper(), "metric": "all"}))
    if not isinstance(payload, dict) or not isinstance(payload.get("metric"), dict):
        return {}
    return dict(payload["metric"])


def get_finnhub_company_news(ticker: str, start_date: str, end_date: str, *, limit: int = 20) -> str:
    symbol = ticker.upper()
    try:
        response = _get("/company-news", {"symbol": symbol, "from": start_date, "to": end_date})
        rows = _rows(response)
    except Exception as exc:
        return f"<Finnhub company news unavailable for {symbol}: {exc}>"
    lines = [f"## {symbol} company news — Finnhub ({start_date} ~ {end_date})", *_source_lines({"news": response})]
    for row in rows[:limit]:
        timestamp = row.get("datetime")
        published = datetime.fromtimestamp(timestamp, UTC).isoformat() if isinstance(timestamp, (int, float)) else ""
        lines += [
            f"### {row.get('headline') or 'Untitled'}",
            f"- Source: {row.get('source') or 'Unknown'}",
            f"- Published: {published}" if published else "- Published: unavailable",
            f"- Link: {row.get('url')}" if row.get("url") else "- Link: unavailable",
            f"- Body excerpt: {row.get('summary')}" if row.get("summary") else "",
            "",
        ]
    return "\n".join(line for line in lines if line).strip() if rows else f"No news found for {symbol}"


def get_finnhub_global_news(curr_date: str, *, look_back_days: int = 7, limit: int = 10) -> str:
    start, end = _date_window(curr_date, look_back_days)
    try:
        response = _get("/news", {"category": "general", "minId": 0})
        rows = _rows(response)
    except Exception as exc:
        return f"<Finnhub global news unavailable for {curr_date}: {exc}>"
    end_ts = datetime.strptime(end, "%Y-%m-%d").replace(tzinfo=UTC).timestamp() + 86400
    start_ts = datetime.strptime(start, "%Y-%m-%d").replace(tzinfo=UTC).timestamp()
    filtered = [row for row in rows if not isinstance(row.get("datetime"), (int, float)) or start_ts <= row["datetime"] <= end_ts]
    lines = [f"## Global market news — Finnhub ({start} ~ {end})", *_source_lines({"news": response})]
    for row in filtered[:limit]:
        lines += [
            f"### {row.get('headline') or 'Untitled'}",
            f"- Source: {row.get('source') or 'Unknown'}",
            f"- Link: {row.get('url')}" if row.get("url") else "- Link: unavailable",
            f"- Body excerpt: {row.get('summary')}" if row.get("summary") else "",
            "",
        ]
    return "\n".join(line for line in lines if line).strip() if filtered else f"No global news found for {curr_date}"
