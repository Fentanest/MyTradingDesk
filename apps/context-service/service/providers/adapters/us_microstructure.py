from __future__ import annotations

"""미장 미시구조.

yfinance가 의도적으로 남는 두 모듈 중 하나다. 옵션 체인, 기관/펀드 보유,
브로커 상향·하향 원문은 Finnhub 무료 경로나 LS 캔들스토어에 대체재가 없다.
OHLCV·회사개요·뉴스·재무제표는 각각 캔들스토어/Finnhub/SEC로 이전했다.

NQ/ES 방향 프록시는 사용자 2026-09-02 결정으로 데스크와 같은 LS GSC/GSH Redis의
QQQ/SPY 스냅샷만 쓴다. KIS CME 티어와 개통 대기는 폐기했다. ETF는 방향·모멘텀
보조자료일 뿐이므로 GSC 등락률만 노출하고 절대가격, ETF 거래량, ETF VWAP은
기각했다. 이 티어가 없으면 구체 사유와 함께 빈 가격 섹션으로 끝낸다. 외부 무료
소스나 LS 해외선물 REST를 되살리는 폴백은 없다. LS o3101/o3105/o3106은 Track B
observer 진단 전용으로 보존한다.
"""

import calendar
import json
import logging
import math
import os
import re
import time
from concurrent.futures import ThreadPoolExecutor, wait
from datetime import date, datetime, timedelta
from typing import Any
from zoneinfo import ZoneInfo

import pandas as pd
import requests
import yfinance as yf

from .common_yfinance import safe_float as _safe_float
from .common_yfinance import safe_int as _safe_int
from .common_yfinance import yf_retry
from .us_cftc import get_cftc_weekly_positioning
from .us_finnhub import get_finnhub_metric

logger = logging.getLogger(__name__)

_REQUEST_HEADERS = {
    "User-Agent": "mytradingdesk-context-service/0.1",
    "Accept": "application/json,text/plain,*/*",
}
_US_FUTUREOPTION_TIMEOUT_SECONDS = 4.0
_US_EQUITY_ZONE = ZoneInfo("America/New_York")
# v2 consumer schema와 프롬프트 호환을 위해 source/schema 값은 그대로 둔다.
# 티어 순서는 더 이상 이 문자열이 아니라 이 모듈의 단일 호출 경로가 결정한다.
_IN_HOUSE_ETF_FALLBACK_SOURCE = "In-house QQQ/SPY (Fallback)"
_IN_HOUSE_ETF_PERCENTAGE_BASIS = "16:00 ET Regular Market Close"
_IN_HOUSE_ETF_STALE_WARNING = "[Market Closed - Stale Snapshot]"
_IN_HOUSE_ETF_PROXIES = (("NQ", "QQQ"), ("ES", "SPY"))
_US_NQ_PROXY_TECH_SYMBOLS = {
    "AAPL",
    "AMD",
    "AMZN",
    "AVGO",
    "GOOG",
    "GOOGL",
    "META",
    "MSFT",
    "NFLX",
    "NVDA",
    "QQQ",
    "TSLA",
}


def _normalize_open_trading_api_base_url(value: str) -> str:
    url = (value or "").strip().rstrip("/")
    if not url:
        return ""
    if re.search(r"/api$", url):
        return url
    return f"{url}/api"


_OPEN_TRADING_API_BASE_URL = _normalize_open_trading_api_base_url(
    os.getenv("OPEN_TRADING_API_BASE_URL", "")
)


def _open_trading_api_error_detail(payload: dict[str, Any]) -> str:
    nested = payload.get("kis_body")
    nested_payload: dict[str, Any] | None = None
    if isinstance(nested, dict):
        nested_payload = nested
    elif isinstance(nested, str) and nested.strip():
        try:
            parsed = json.loads(nested)
        except (TypeError, ValueError):
            parsed = None
        if isinstance(parsed, dict):
            nested_payload = parsed

    # Gateway의 generic HTTP 문구보다 실제 KIS msg_cd/msg1을 우선한다. 원문 전체는
    # 오류 문자열에 복제하지 않아 계좌성 응답이 다른 호출에 섞여도 노출되지 않는다.
    for candidate in (nested_payload, payload):
        if not isinstance(candidate, dict):
            continue
        message = str(candidate.get("msg1") or candidate.get("message") or "").strip()
        code = str(candidate.get("msg_cd") or "").strip()
        detail = " ".join(part for part in (code, message) if part)
        if detail:
            return detail
    return ""


def _safe_scalar(value: Any) -> str:
    if value is None:
        return "-"
    if isinstance(value, float):
        if pd.isna(value):
            return "-"
        return f"{value}"
    return str(value)


def _us_symbol_from_ticker(ticker: str) -> str:
    symbol = (ticker or "").strip().upper()
    if "." in symbol:
        symbol = symbol.split(".", 1)[0]
    return re.sub(r"[^A-Z0-9-]", "", symbol)


def _us_derivatives_proxy_product(ticker: str) -> str:
    symbol = _us_symbol_from_ticker(ticker)
    return "NQ" if symbol in _US_NQ_PROXY_TECH_SYMBOLS else "ES"


def _get_open_trading_api_raw_payload(
    path: str,
    *,
    params: dict[str, str],
    timeout_seconds: float,
) -> tuple[dict[str, Any] | None, str]:
    if not _OPEN_TRADING_API_BASE_URL:
        return None, "open-trading-api base URL is not configured"
    try:
        response = requests.get(
            f"{_OPEN_TRADING_API_BASE_URL}{path}",
            params=params,
            headers=_REQUEST_HEADERS,
            timeout=timeout_seconds,
        )
        payload = response.json()
        response.raise_for_status()
    except Exception as exc:
        error_payload = locals().get("payload")
        if isinstance(error_payload, dict):
            detail = _open_trading_api_error_detail(error_payload)
            if detail:
                return None, detail
        return None, type(exc).__name__

    if not isinstance(payload, dict):
        return None, "non-object response"
    if payload.get("status") == "error":
        return None, _open_trading_api_error_detail(payload) or "gateway error"
    rt_cd = str(payload.get("rt_cd") or "").strip()
    if rt_cd and rt_cd != "0":
        code = str(payload.get("msg_cd") or "").strip()
        message = str(payload.get("msg1") or "KIS request failed").strip()
        return None, " ".join(part for part in (code, message) if part)
    return payload, ""


def _nth_weekday(year: int, month: int, weekday: int, occurrence: int) -> date:
    first = date(year, month, 1)
    offset = (weekday - first.weekday()) % 7
    return first + timedelta(days=offset + 7 * (occurrence - 1))


def _last_weekday(year: int, month: int, weekday: int) -> date:
    if month == 12:
        next_month = date(year + 1, 1, 1)
    else:
        next_month = date(year, month + 1, 1)
    last = next_month - timedelta(days=1)
    return last - timedelta(days=(last.weekday() - weekday) % 7)


def _observed_weekday(value: date) -> date:
    if value.weekday() == calendar.SATURDAY:
        return value - timedelta(days=1)
    if value.weekday() == calendar.SUNDAY:
        return value + timedelta(days=1)
    return value


def _easter_sunday(year: int) -> date:
    """Gregorian Easter (Meeus/Jones/Butcher), used for Good Friday."""
    a = year % 19
    b, c = divmod(year, 100)
    d, e = divmod(b, 4)
    f = (b + 8) // 25
    g = (b - f + 1) // 3
    h = (19 * a + b - d - g + 15) % 30
    i, k = divmod(c, 4)
    ell = (32 + 2 * e + 2 * i - h - k) % 7
    m = (a + 11 * h + 22 * ell) // 451
    month = (h + ell - 7 * m + 114) // 31
    day = (h + ell - 7 * m + 114) % 31 + 1
    return date(year, month, day)


def _us_equity_full_holidays(year: int) -> set[date]:
    """NYSE/Nasdaq 정규장 하루 전체 휴장 규칙. 임시 국가애도 휴장은 feed 부재로 닫힌다."""
    holidays = {
        _observed_weekday(date(year, 1, 1)),
        _nth_weekday(year, 1, calendar.MONDAY, 3),
        _nth_weekday(year, 2, calendar.MONDAY, 3),
        _easter_sunday(year) - timedelta(days=2),
        _last_weekday(year, 5, calendar.MONDAY),
        _observed_weekday(date(year, 7, 4)),
        _nth_weekday(year, 9, calendar.MONDAY, 1),
        _nth_weekday(year, 11, calendar.THURSDAY, 4),
        _observed_weekday(date(year, 12, 25)),
    }
    if year >= 2022:
        holidays.add(_observed_weekday(date(year, 6, 19)))
    return holidays


def _is_us_equity_full_holiday(value: date) -> bool:
    # 전년도/차년도 고정 휴일의 관측일이 연도 경계를 넘는 경우까지 포함한다.
    return any(
        value in _us_equity_full_holidays(year)
        for year in (value.year - 1, value.year, value.year + 1)
    )


def _now_us_equity() -> datetime:
    return datetime.now(tz=_US_EQUITY_ZONE)


def _in_house_etf_snapshot_warning(at: datetime | None = None) -> str | None:
    current = at or _now_us_equity()
    if current.tzinfo is None:
        raise ValueError("in-house ETF stale-snapshot clock must be timezone-aware")
    current_et = current.astimezone(_US_EQUITY_ZONE)
    minute = current_et.hour * 60 + current_et.minute
    deadzone = minute >= 20 * 60 or minute < 4 * 60
    weekend = current_et.weekday() >= calendar.SATURDAY
    holiday = _is_us_equity_full_holiday(current_et.date())
    if deadzone or weekend or holiday:
        return _IN_HOUSE_ETF_STALE_WARNING
    return None


def _strict_finite_float(value: Any) -> float | None:
    if value is None or isinstance(value, bool):
        return None
    try:
        parsed = float(str(value).replace(",", "").strip())
    except (TypeError, ValueError):
        return None
    return parsed if math.isfinite(parsed) else None


def _get_in_house_etf_payload() -> tuple[dict[str, Any] | None, str]:
    payload, error = _get_open_trading_api_raw_payload(
        "/markets/realtime/prices",
        params={"codes": ",".join(symbol for _, symbol in _IN_HOUSE_ETF_PROXIES)},
        timeout_seconds=_US_FUTUREOPTION_TIMEOUT_SECONDS,
    )
    if payload is None:
        return None, error or "in-house LS realtime response is unavailable"
    if str(payload.get("source") or "").strip().lower() != "ls-redis":
        return None, "in-house realtime response did not identify the LS Redis source"

    quotes = payload.get("quotes")
    if not isinstance(quotes, list):
        return None, "in-house realtime response has no quote list"
    by_symbol = {
        str(quote.get("code") or "").strip().upper(): quote
        for quote in quotes
        if isinstance(quote, dict)
    }
    proxies: list[dict[str, Any]] = []
    for product, symbol in _IN_HOUSE_ETF_PROXIES:
        quote = by_symbol.get(symbol)
        if not quote or quote.get("present") is not True:
            return None, f"{symbol} LS realtime snapshot is unavailable"
        change_percent = _strict_finite_float(quote.get("change_pct"))
        if change_percent is None:
            return None, f"{symbol} LS realtime change percentage is unavailable"
        proxies.append(
            {
                "futures_product": product,
                "etf_symbol": symbol,
                "change_percent": change_percent,
                "volume": None,
                "vwap": None,
            }
        )

    result: dict[str, Any] = {
        "source": _IN_HOUSE_ETF_FALLBACK_SOURCE,
        "schema": "etf_percentage_fallback_v1",
        "scope": "direction_and_momentum_only",
        "percentage_basis": _IN_HOUSE_ETF_PERCENTAGE_BASIS,
        "proxies": proxies,
    }
    warning = _in_house_etf_snapshot_warning()
    if warning:
        result["warning"] = warning
    return result, ""


def _render_in_house_etf_primary(
    ticker: str,
    *,
    payload: dict[str, Any],
) -> list[str]:
    return [
        f"## In-house ETF direction proxy for {ticker}",
        "",
        "- Primary price proxy: LS GSC/GSH Redis QQQ/SPY percentage snapshots.",
        "- Proxy limit: QQQ/SPY provide direction and momentum only; futures basis, absolute price, volume, and VWAP are not substituted.",
        "",
        "```json",
        json.dumps(payload, ensure_ascii=False, indent=2),
        "```",
    ]


def _get_open_trading_api_us_orderbook(ticker: str) -> dict[str, Any] | None:
    if not _OPEN_TRADING_API_BASE_URL:
        return None

    symbol = _us_symbol_from_ticker(ticker)
    if not symbol:
        return None

    try:
        response = requests.get(
            f"{_OPEN_TRADING_API_BASE_URL}/overseas-stock/quote/orderbook/{symbol}",
            headers=_REQUEST_HEADERS,
            timeout=8,
        )
        response.raise_for_status()
        payload = response.json()
    except Exception:
        return None
    if not isinstance(payload, dict) or payload.get("status") != "success":
        return None
    data = payload.get("data")
    return data if isinstance(data, dict) else None


def get_options_chain_analysis(ticker: str, curr_date: str | None = None, expiries_limit: int = 2) -> str:
    del curr_date
    try:
        ticker_obj = yf.Ticker(ticker.upper())
        expiries = list(yf_retry(lambda: ticker_obj.options) or [])
    except Exception as exc:
        return f"<options chain unavailable: {type(exc).__name__}>"

    if not expiries:
        return f"<options chain unavailable: no listed options found for {ticker}>"

    lines = [f"## Options chain analysis for {ticker}", ""]
    parsed = 0
    for expiry in expiries[:expiries_limit]:
        try:
            chain = yf_retry(lambda: ticker_obj.option_chain(expiry))
        except Exception:
            continue
        calls = chain.calls.copy()
        puts = chain.puts.copy()
        if calls.empty and puts.empty:
            continue

        call_oi = int(calls.get("openInterest", pd.Series(dtype=float)).fillna(0).sum()) if not calls.empty else 0
        put_oi = int(puts.get("openInterest", pd.Series(dtype=float)).fillna(0).sum()) if not puts.empty else 0
        call_vol = int(calls.get("volume", pd.Series(dtype=float)).fillna(0).sum()) if not calls.empty else 0
        put_vol = int(puts.get("volume", pd.Series(dtype=float)).fillna(0).sum()) if not puts.empty else 0
        pcr = round((put_oi / call_oi), 3) if call_oi else "-"

        lines.append(f"### Expiry {expiry}")
        lines.append(f"- Call OI / Put OI: {call_oi} / {put_oi}")
        lines.append(f"- Call volume / Put volume: {call_vol} / {put_vol}")
        lines.append(f"- Put-call OI ratio: {pcr}")

        if not calls.empty:
            top_calls = calls.sort_values(["openInterest", "volume"], ascending=False).head(3)
            lines.append("- Top call strikes by OI:")
            for _, row in top_calls.iterrows():
                lines.append(
                    f"  - strike={_safe_scalar(row.get('strike'))}, oi={_safe_scalar(row.get('openInterest'))}, "
                    f"vol={_safe_scalar(row.get('volume'))}, iv={_safe_scalar(row.get('impliedVolatility'))}"
                )
        if not puts.empty:
            top_puts = puts.sort_values(["openInterest", "volume"], ascending=False).head(3)
            lines.append("- Top put strikes by OI:")
            for _, row in top_puts.iterrows():
                lines.append(
                    f"  - strike={_safe_scalar(row.get('strike'))}, oi={_safe_scalar(row.get('openInterest'))}, "
                    f"vol={_safe_scalar(row.get('volume'))}, iv={_safe_scalar(row.get('impliedVolatility'))}"
                )
        lines.append("")
        parsed += 1

    if parsed == 0:
        return f"<options chain unavailable: option expiries exist but could not be parsed for {ticker}>"
    return "\n".join(lines).strip()


def get_realtime_quote_orderbook(ticker: str, curr_date: str | None = None) -> str:
    del curr_date
    orderbook = _get_open_trading_api_us_orderbook(ticker)
    if orderbook:
        ask_prices = list(orderbook.get("ask_prices") or [])
        ask_volumes = list(orderbook.get("ask_volumes") or [])
        bid_prices = list(orderbook.get("bid_prices") or [])
        bid_volumes = list(orderbook.get("bid_volumes") or [])

        lines = [f"## US order-book snapshot for {ticker}", ""]
        lines.append("- Source: open-trading-api -> LS GSC/GSH realtime store")
        lines.append(f"- Exchange / symbol: {_safe_scalar(orderbook.get('exchange'))} / {_safe_scalar(orderbook.get('stock_code'))}")
        lines.append(f"- Current price / currency: {_safe_scalar(orderbook.get('current_price'))} / {_safe_scalar(orderbook.get('currency'))}")
        lines.append(
            f"- Open / high / low / base: {_safe_scalar(orderbook.get('open_price'))} / "
            f"{_safe_scalar(orderbook.get('high_price'))} / {_safe_scalar(orderbook.get('low_price'))} / "
            f"{_safe_scalar(orderbook.get('base_price'))}"
        )
        lines.append(
            f"- Total bid / ask volume: {_safe_scalar(orderbook.get('total_bid_volume'))} / "
            f"{_safe_scalar(orderbook.get('total_ask_volume'))}"
        )
        lines.append(
            f"- Trade date / time: {_safe_scalar(orderbook.get('trade_date'))} / "
            f"{_safe_scalar(orderbook.get('trade_time'))}"
        )
        if orderbook.get("expected_price") or orderbook.get("expected_volume"):
            lines.append(
                f"- Expected price / expected volume: {_safe_scalar(orderbook.get('expected_price'))} / "
                f"{_safe_scalar(orderbook.get('expected_volume'))}"
            )
        lines.append("")
        lines.append("### 10-level ladder")

        level_count = min(len(ask_prices), len(ask_volumes), len(bid_prices), len(bid_volumes), 10)
        populated_levels = 0
        for idx in range(level_count):
            if any(
                [
                    _safe_float(bid_prices[idx]),
                    _safe_int(bid_volumes[idx]),
                    _safe_float(ask_prices[idx]),
                    _safe_int(ask_volumes[idx]),
                ]
            ):
                populated_levels += 1
            lines.append(
                f"- L{idx + 1}: bid {_safe_scalar(bid_prices[idx])} x {_safe_scalar(bid_volumes[idx])} | "
                f"ask {_safe_scalar(ask_prices[idx])} x {_safe_scalar(ask_volumes[idx])}"
            )

        if populated_levels == 0:
            lines.append("- Upstream responded successfully, but no populated ladder levels were present in the current snapshot.")

        lines.append("")
        lines.append(
            "- Note: price and ladder are read from the same-trading-day LS GSC/GSH store; "
            "missing or stale data is not filled from KIS."
        )
        return "\n".join(lines).strip()

    return "<quote / order-book snapshot unavailable: open-trading-api returned no usable snapshot>"


def get_institutional_broker_flow(ticker: str, curr_date: str | None = None) -> str:
    del curr_date
    ticker_obj = yf.Ticker(ticker.upper())
    lines = [f"## US institutional / broker flow for {ticker}", ""]
    found = False

    for label, accessor in (
        ("Institutional holders", lambda: ticker_obj.institutional_holders),
        ("Mutual fund holders", lambda: ticker_obj.mutualfund_holders),
    ):
        try:
            df = yf_retry(accessor)
        except Exception:
            df = None
        if df is None or getattr(df, "empty", True):
            continue
        found = True
        lines.append(f"### {label}")
        for _, row in df.head(5).iterrows():
            holder = _safe_scalar(row.get("Holder") or row.get("holder"))
            shares = _safe_scalar(row.get("Shares") or row.get("shares"))
            value = _safe_scalar(row.get("Value") or row.get("value"))
            pct = _safe_scalar(row.get("% Out") or row.get("pctHeld"))
            lines.append(f"- {holder}: shares={shares}, value={value}, pct={pct}")
        lines.append("")

    try:
        upgrades = yf_retry(lambda: ticker_obj.upgrades_downgrades)
    except Exception:
        upgrades = None
    if upgrades is not None and not getattr(upgrades, "empty", True):
        found = True
        lines.append("### Recent broker actions")
        # yfinance 의 upgrades_downgrades 인덱스명은 `GradeDate` 다. `Date` 로 읽으면
        # 항상 None 이 찍혀 LLM 에게 날짜 없는 브로커 액션이 들어간다.
        table = upgrades.reset_index().head(5)
        for _, row in table.iterrows():
            when = _safe_scalar(
                row.get("GradeDate")
                if row.get("GradeDate") is not None
                else (row.get("Date") if row.get("Date") is not None else row.get("index"))
            )
            lines.append(
                f"- {when}: {row.get('Firm')} | action={row.get('Action')} | "
                f"from={row.get('FromGrade')} -> to={row.get('ToGrade')}"
            )
        lines.append("")

    if not found:
        return f"<institutional / broker flow unavailable: no yfinance institutional or broker-action tables found for {ticker}>"
    return "\n".join(lines).strip()


def get_short_interest_data(ticker: str, curr_date: str | None = None) -> str:
    del curr_date
    try:
        metric = get_finnhub_metric(ticker)
    except Exception as exc:
        return f"<short-interest data unavailable: {type(exc).__name__}>"

    lines = [f"## Short-interest data for {ticker}", ""]
    for label, value in (
        ("Short interest", metric.get("shortInterest")),
        ("Short-interest ratio", metric.get("shortInterestRatio")),
        ("Short percent of float", metric.get("shortPercentFloat")),
        ("Short percent of shares outstanding", metric.get("shortPercentOutstanding")),
    ):
        if value is not None:
            lines.append(f"- {label}: {value}")
    if len(lines) == 2:
        return f"<short-interest data unavailable: no short-interest fields found for {ticker}>"
    return "\n".join(lines).strip()


def get_us_derivatives_context_summary(ticker: str, curr_date: str | None = None) -> str:
    del curr_date
    product_code = _us_derivatives_proxy_product(ticker)
    cftc = get_cftc_weekly_positioning(product_code)
    payload, price_error = _get_in_house_etf_payload()
    if payload is not None:
        lines = _render_in_house_etf_primary(ticker, payload=payload)
    else:
        reason = price_error or "empty in-house response"
        logger.warning(
            "NQ/ES microstructure in-house QQQ/SPY tier failed (%s); omitting the empty price section",
            reason,
        )
        lines = [f"## In-house ETF direction proxy for {ticker}", ""]
        lines.append(f"- Price status: unavailable ({reason}).")
        lines.append(
            "- Price note: the price section stays empty; no second-tier or guessed-contract value is used."
        )
    if cftc:
        lines.extend(
            [
                "",
                "### Weekly CFTC positioning (separate from the delivery contract quote)",
                f"- Source / cadence: {cftc['source']} / {cftc['cadence']}",
                f"- CFTC market / code: {cftc['market_name']} / {cftc['contract_market_code']}",
                f"- Positions as of: {cftc['as_of_date']} (Tuesday); release: {cftc['release_schedule']}",
                f"- Open interest / weekly change: {_safe_scalar(cftc.get('open_interest_all'))} / "
                f"{_safe_scalar(cftc.get('change_open_interest'))}",
                f"- Asset manager long / short (weekly change): "
                f"{_safe_scalar(cftc.get('asset_manager_long'))} / {_safe_scalar(cftc.get('asset_manager_short'))} "
                f"({_safe_scalar(cftc.get('change_asset_manager_long'))} / "
                f"{_safe_scalar(cftc.get('change_asset_manager_short'))})",
                f"- Leveraged funds long / short (weekly change): "
                f"{_safe_scalar(cftc.get('leveraged_funds_long'))} / {_safe_scalar(cftc.get('leveraged_funds_short'))} "
                f"({_safe_scalar(cftc.get('change_leveraged_funds_long'))} / "
                f"{_safe_scalar(cftc.get('change_leveraged_funds_short'))})",
                f"- Cache: {cftc['cache_status']}; expires at {cftc['cache_expires_at_utc']}",
            ]
        )
    else:
        lines.extend(
            [
                "",
                "### Weekly CFTC positioning",
                "- Status: unavailable; no alternate positioning source is used.",
            ]
        )
    return "\n".join(lines).strip()


def get_market_microstructure_overview(
    ticker: str,
    curr_date: str | None = None,
    *,
    options_expiries_limit: int = 2,
    timeout_seconds: float = 30.0,
) -> str:
    task_specs = [
        ("orderbook", get_realtime_quote_orderbook),
        (
            "options",
            lambda symbol, analysis_date: get_options_chain_analysis(
                symbol,
                analysis_date,
                expiries_limit=options_expiries_limit,
            ),
        ),
        ("derivatives_context", get_us_derivatives_context_summary),
        ("broker_flow", lambda symbol, analysis_date: get_institutional_broker_flow(symbol, analysis_date)),
        ("short_interest", lambda symbol, analysis_date: get_short_interest_data(symbol, analysis_date)),
    ]
    rendered_blocks: dict[str, str] = {}
    deadline = time.monotonic() + max(0.001, float(timeout_seconds))
    executor = ThreadPoolExecutor(max_workers=len(task_specs))
    try:
        future_map = {name: executor.submit(func, ticker, curr_date) for name, func in task_specs}
        done, pending = wait(future_map.values(), timeout=max(0, deadline - time.monotonic()))
        for future in pending:
            future.cancel()
        for name, future in future_map.items():
            if future not in done:
                rendered_blocks[name] = f"<{name} unavailable: TimeBudgetExceeded>"
                continue
            try:
                rendered_blocks[name] = str(future.result() or "").strip()
            except Exception as exc:
                rendered_blocks[name] = f"<{name} unavailable: {type(exc).__name__}>"
    finally:
        # Running threads finish under their own source timeouts.
        executor.shutdown(wait=False, cancel_futures=True)

    ordered_blocks = [
        rendered_blocks.get(name, "").strip()
        for name, _ in task_specs
        if rendered_blocks.get(name, "").strip()
    ]
    return "\n\n".join(ordered_blocks).strip()
