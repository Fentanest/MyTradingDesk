from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor, TimeoutError as FutureTimeoutError
from datetime import datetime, timedelta
import os
import re
import time
from io import StringIO
from typing import Any, Optional

import pandas as pd
import requests
import yfinance as yf

from ._clock import KST, kst_now
from .common_yfinance import safe_float as _safe_float
from .common_yfinance import safe_int as _safe_int
from .common_yfinance import yf_retry
from .kr_krx import get_derivatives_daily_snapshot_krx
from .kr_web_common import DEFAULT_HEADERS, fetch_text, stock_code_from_ticker

# ---------------------------------------------------------------------------
# Lazy ENV readers — read at call time so that runtime changes are reflected.
# ---------------------------------------------------------------------------

def _normalize_open_trading_api_base_url(value: str) -> str:
    url = (value or "").strip().rstrip("/")
    if not url:
        return ""
    if re.search(r"/api$", url):
        return url
    return f"{url}/api"


_OPEN_TRADING_API_BASE_URL = ""


def _get_open_trading_api_base_url() -> str:
    if _OPEN_TRADING_API_BASE_URL:
        return _normalize_open_trading_api_base_url(_OPEN_TRADING_API_BASE_URL)
    return _normalize_open_trading_api_base_url(
        os.getenv("OPEN_TRADING_API_BASE_URL", "")
    )
_KR_PRICE_TIMEOUT_SECONDS = 2.5
_KR_ORDERBOOK_TIMEOUT_SECONDS = 4.0
_KR_BROKER_FLOW_TIMEOUT_SECONDS = 2.5
_KR_SHORT_LOAN_TIMEOUT_SECONDS = 4.0
_KR_FUTUREOPTION_TIMEOUT_SECONDS = 4.0


# Cross-service NOTE: _safe_scalar, _flatten_columns,
# _normalize_open_trading_api_base_url have identical implementations in
# tradingagents/dataflows/advanced_market_data.py. _safe_int/_safe_float are
# aliases of this service boundary's common_yfinance helpers. Keep only the
# remaining intentional cross-service forks in sync when modifying.
def _safe_scalar(value: Any) -> str:
    if value is None:
        return "-"
    if isinstance(value, float):
        if pd.isna(value):
            return "-"
        return f"{value}"
    return str(value)


def _first_present_value(mapping: dict[str, Any], keys: tuple[str, ...]) -> str:
    for key in keys:
        value = mapping.get(key)
        if value in (None, ""):
            continue
        text = str(value).strip()
        if text:
            return text
    return "-"


def _flatten_columns(df: pd.DataFrame) -> list[str]:
    flattened: list[str] = []
    for col in df.columns:
        if isinstance(col, tuple):
            flattened.append(" ".join(str(part) for part in col if part and str(part) != "nan").strip())
        else:
            flattened.append(str(col).strip())
    return flattened


def _get_open_trading_api_kr_orderbook(ticker: str, max_retries: int = 3) -> dict[str, Any] | None:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code or not _get_open_trading_api_base_url():
        return None

    for attempt in range(max_retries):
        try:
            response = requests.get(
                f"{_get_open_trading_api_base_url()}/domestic-stock/quote/orderbook/{stock_code}",
                params={"market": "UN"},
                headers=DEFAULT_HEADERS,
                timeout=_KR_ORDERBOOK_TIMEOUT_SECONDS,
            )
            response.raise_for_status()
            payload = response.json()
            if isinstance(payload, dict):
                if payload.get("status") == "success":
                    data = payload.get("data")
                    if isinstance(data, dict):
                        return data
        except Exception:
            pass
        if attempt < max_retries - 1:
            time.sleep(0.5)

    return None


def _get_open_trading_api_payload(
    path: str,
    *,
    params: dict[str, str],
    timeout_seconds: float,
    max_retries: int = 3,
) -> dict[str, Any] | None:
    if not _get_open_trading_api_base_url():
        return None

    for attempt in range(max_retries):
        try:
            response = requests.get(
                f"{_get_open_trading_api_base_url()}{path}",
                params=params,
                headers=DEFAULT_HEADERS,
                timeout=timeout_seconds,
            )
            response.raise_for_status()
            payload = response.json()
            if isinstance(payload, dict):
                if payload.get("status") == "success":
                    data = payload.get("data")
                    if isinstance(data, dict):
                        return data
                elif payload.get("status") == "error":
                    pass
                else:
                    return payload
        except Exception:
            pass
        if attempt < max_retries - 1:
            time.sleep(0.5)

    return None


def _get_open_trading_api_kr_price_snapshot(ticker: str) -> dict[str, Any] | None:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return None

    return _get_open_trading_api_payload(
        f"/domestic-stock/quote/price/{stock_code}",
        params={},
        timeout_seconds=_KR_PRICE_TIMEOUT_SECONDS,
    )


def _history_window(curr_date: Optional[str], *, lookback_days: int = 21) -> tuple[str, str]:
    now = kst_now()
    try:
        base = datetime.strptime(curr_date, "%Y-%m-%d").replace(tzinfo=KST) if curr_date else now
    except ValueError:
        base = now
    if base > now:
        base = now
    start = base - timedelta(days=lookback_days)
    return start.strftime("%Y%m%d"), base.strftime("%Y%m%d")


def _list_output_rows(value: Any) -> list[dict[str, Any]]:
    if isinstance(value, list):
        return [entry for entry in value if isinstance(entry, dict)]
    if isinstance(value, dict):
        return [value]
    return []


def _latest_row(rows: list[dict[str, Any]], date_keys: tuple[str, ...]) -> dict[str, Any] | None:
    if not rows:
        return None

    def _date_value(row: dict[str, Any]) -> str:
        for key in date_keys:
            raw = str(row.get(key) or "").strip()
            if raw:
                return raw
        return ""

    sorted_rows = sorted(rows, key=_date_value, reverse=True)
    return sorted_rows[0] if sorted_rows else None


def _recent_rows(rows: list[dict[str, Any]], date_keys: tuple[str, ...], *, limit: int = 3) -> list[dict[str, Any]]:
    if not rows:
        return []

    def _date_value(row: dict[str, Any]) -> str:
        for key in date_keys:
            raw = str(row.get(key) or "").strip()
            if raw:
                return raw
        return ""

    return sorted(rows, key=_date_value, reverse=True)[:limit]


def _get_open_trading_api_kr_short_loan(
    ticker: str,
    curr_date: Optional[str] = None,
) -> dict[str, Any] | None:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return None
    start_date, end_date = _history_window(curr_date)
    return _get_open_trading_api_payload(
        f"/domestic-stock/quote/short-loan/{stock_code}",
        params={
            "from": start_date,
            "to": end_date,
        },
        timeout_seconds=_KR_SHORT_LOAN_TIMEOUT_SECONDS,
    )


def _get_open_trading_api_kr_domestic_future_summary() -> dict[str, Any] | None:
    return _get_open_trading_api_payload(
        "/domestic-fo/quote/ls-summary",
        params={},
        timeout_seconds=_KR_FUTUREOPTION_TIMEOUT_SECONDS,
    )


def get_domestic_price_snapshot_ls(ticker: str, curr_date: Optional[str] = None) -> str:
    del curr_date
    stock_code = stock_code_from_ticker(ticker)
    snapshot = _get_open_trading_api_kr_price_snapshot(ticker)
    if snapshot:
        lines = [f"## KIS current price snapshot for {ticker}", ""]
        lines.append("- Source: open-trading-api -> KIS FHKST01010100")
        lines.append(f"- Stock code: {stock_code or '-'}")
        lines.append(f"- Current price: {_safe_scalar(snapshot.get('price'))}")
        lines.append(f"- Change / rate: {_safe_scalar(snapshot.get('change'))} / {_safe_scalar(snapshot.get('change_rate'))}%")
        lines.append(f"- High / low: {_safe_scalar(snapshot.get('high'))} / {_safe_scalar(snapshot.get('low'))}")
        lines.append(f"- Volume: {_safe_scalar(snapshot.get('volume'))}")
        lines.append(f"- 52-week high / low: {_safe_scalar(snapshot.get('w52_high'))} / {_safe_scalar(snapshot.get('w52_low'))}")
        lines.append(f"- Market cap: {_safe_scalar(snapshot.get('market_cap'))}")
        if snapshot.get("foreign_ownership") not in (None, "", 0):
            lines.append(f"- Foreign ownership: {_safe_scalar(snapshot.get('foreign_ownership'))}%")
        if snapshot.get("per") not in (None, "", 0):
            lines.append(f"- PER / PBR: {_safe_scalar(snapshot.get('per'))} / {_safe_scalar(snapshot.get('pbr'))}")
        return "\n".join(lines).strip()

    return (
        f"## KIS current price snapshot for {ticker}\n\n"
        "- Status: KIS stock quote snapshot is currently unavailable.\n"
        "- Note: the missing KIS value is not filled with another broker's quote.\n"
    ).strip()


def get_realtime_quote_orderbook(ticker: str, curr_date: Optional[str] = None) -> str:
    del curr_date
    stock_code = stock_code_from_ticker(ticker)
    orderbook = _get_open_trading_api_kr_orderbook(ticker)
    if orderbook:
        ask_prices = list(orderbook.get("ask_prices") or [])
        ask_volumes = list(orderbook.get("ask_volumes") or [])
        bid_prices = list(orderbook.get("bid_prices") or [])
        bid_volumes = list(orderbook.get("bid_volumes") or [])

        lines = [f"## Full 10-level order-book snapshot for {ticker}", ""]
        lines.append("- Source: open-trading-api -> KIS realtime / LS subscription extension")
        lines.append(f"- Stock name: {_safe_scalar(orderbook.get('stock_name'))}")
        lines.append(f"- Current price: {_safe_scalar(orderbook.get('current_price'))}")
        lines.append(
            f"- Total bid / ask volume: {_safe_scalar(orderbook.get('total_bid_volume'))} / "
            f"{_safe_scalar(orderbook.get('total_ask_volume'))}"
        )
        lines.append(
            f"- Expected price / expected volume: {_safe_scalar(orderbook.get('expected_price'))} / "
            f"{_safe_scalar(orderbook.get('expected_volume'))}"
        )
        lines.append("")
        lines.append("### 10-level ladder")

        level_count = min(len(ask_prices), len(ask_volumes), len(bid_prices), len(bid_volumes), 10)
        for idx in range(level_count):
            lines.append(
                f"- L{idx + 1}: bid {_safe_scalar(bid_prices[idx])} x {_safe_scalar(bid_volumes[idx])} | "
                f"ask {_safe_scalar(ask_prices[idx])} x {_safe_scalar(ask_volumes[idx])}"
            )
        if level_count == 0:
            lines.append("- No level data returned from upstream orderbook provider.")

        lines.append("")
        lines.append(
            "- Note: Korean equities are exposed here as a real-time 10-level ladder through the sibling open-trading-api stack, "
            "which normalizes broker order-book snapshots for downstream consumers."
        )
        return "\n".join(lines).strip()

    if stock_code:
        return (
            f"## Quote and top-of-book snapshot for {ticker}\n\n"
            "- Status: upstream broker order-book snapshot is currently unavailable.\n"
            "- Note: the selected Korean session is preserved; missing values are not filled from another broker or Yahoo.\n"
        ).strip()

    try:
        ticker_obj = yf.Ticker(ticker.upper())
        fast_info = yf_retry(lambda: dict(ticker_obj.fast_info), max_retries=0)
    except Exception:
        fast_info = {}

    try:
        info = yf_retry(lambda: ticker_obj.info, max_retries=0)
    except Exception as exc:
        info = {}
        if not fast_info:
            return f"<quote / order-book snapshot unavailable: {type(exc).__name__}>"

    bid = info.get("bid")
    ask = info.get("ask")
    bid_size = info.get("bidSize")
    ask_size = info.get("askSize")
    last_price = (
        info.get("regularMarketPrice")
        or fast_info.get("lastPrice")
        or fast_info.get("regularMarketPrice")
        or info.get("currentPrice")
    )
    prev_close = info.get("regularMarketPreviousClose") or fast_info.get("previousClose")
    volume = info.get("regularMarketVolume") or fast_info.get("lastVolume")
    spread = (ask - bid) if isinstance(bid, (int, float)) and isinstance(ask, (int, float)) else None

    lines = [f"## Quote and top-of-book snapshot for {ticker}", ""]
    lines.append(f"- Last / previous close: {_safe_scalar(last_price)} / {_safe_scalar(prev_close)}")
    lines.append(f"- Bid / ask: {_safe_scalar(bid)} / {_safe_scalar(ask)}")
    lines.append(f"- Bid size / ask size: {_safe_scalar(bid_size)} / {_safe_scalar(ask_size)}")
    lines.append(f"- Spread: {_safe_scalar(spread)}")
    lines.append(f"- Volume: {_safe_scalar(volume)}")
    lines.append(f"- Exchange: {_safe_scalar(info.get('exchange'))}")
    lines.append(f"- Currency: {_safe_scalar(info.get('currency'))}")
    lines.append(
        "- Note: full 10-level Korean order-book depth is not exposed from a stable public JSON endpoint in this project yet; "
        "the snapshot above reflects top-of-book quote data when available."
    )
    return "\n".join(lines).strip()


def get_options_chain_analysis(ticker: str, curr_date: Optional[str] = None, *, expiries_limit: int = 2) -> str:
    del curr_date
    if stock_code_from_ticker(ticker):
        return (
            f"## Options chain analysis for {ticker}\n\n"
            "- Status: stock-level listed equity options chain is not fetched for Korean equities in this lightweight context-service path.\n"
            "- Note: Korean derivatives context is covered separately through official KRX/LS market and short/loan feeds when available.\n"
        ).strip()
    try:
        ticker_obj = yf.Ticker(ticker.upper())
        expiries = list(yf_retry(lambda: ticker_obj.options, max_retries=0) or [])
    except Exception as exc:
        return f"<options chain unavailable: {type(exc).__name__}>"

    if not expiries:
        return f"<options chain unavailable: no listed options found for {ticker}>"

    lines = [f"## Options chain analysis for {ticker}", ""]
    parsed = 0
    for expiry in expiries[:expiries_limit]:
        try:
            chain = yf_retry(lambda: ticker_obj.option_chain(expiry), max_retries=0)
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


def _format_kr_broker_and_flow(ticker: str) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<institutional / broker flow unavailable: unsupported ticker format {ticker}>"

    try:
        html_text = fetch_text(
            f"https://finance.naver.com/item/frgn.naver?code={stock_code}",
            timeout=_KR_BROKER_FLOW_TIMEOUT_SECONDS,
        )
        tables = pd.read_html(StringIO(html_text))
    except Exception as exc:
        return f"<institutional / broker flow unavailable: {type(exc).__name__}>"

    broker_table = None
    history_table = None
    for table in tables:
        flattened = _flatten_columns(table)
        if any("매도상위" in col for col in flattened) and any("매수상위" in col for col in flattened):
            broker_table = table.copy()
        if any("기관" in col for col in flattened) and any("외국인" in col for col in flattened):
            history_table = table.copy()

    lines = [f"## Korean institutional / broker flow for {ticker}", ""]
    if broker_table is not None:
        broker_table.columns = _flatten_columns(broker_table)
        broker_rows = broker_table.dropna(how="all").head(8)
        lines.append("### Broker ranking snapshot")
        for _, row in broker_rows.iterrows():
            sell_broker = _safe_scalar(row.get("매도상위"))
            buy_broker = _safe_scalar(row.get("매수상위"))
            if sell_broker == "-" and buy_broker == "-":
                continue
            lines.append(
                f"- Sell top: {sell_broker} ({_safe_scalar(row.get('거래량'))}) | "
                f"Buy top: {buy_broker} ({_safe_scalar(row.get('거래량.1'))})"
            )
        lines.append("")

    if history_table is not None:
        history_table.columns = _flatten_columns(history_table)
        history_rows = history_table.dropna(how="all").head(5)
        lines.append("### Foreign / institution history")
        for _, row in history_rows.iterrows():
            date = _safe_scalar(row.get("날짜 날짜"))
            close = _safe_scalar(row.get("종가 종가"))
            inst = _safe_scalar(row.get("기관 순매매량"))
            foreign = _safe_scalar(row.get("외국인 순매매량"))
            holding = _safe_scalar(row.get("외국인 보유율"))
            if date == "-":
                continue
            lines.append(
                f"- {date}: close={close}, institution net={inst}, foreign net={foreign}, foreign holding={holding}"
            )
        lines.append("")

    if len(lines) == 2:
        return f"<institutional / broker flow unavailable: no parseable Naver investor tables found for {ticker}>"
    return "\n".join(lines).strip()


def get_institutional_broker_flow(ticker: str, curr_date: Optional[str] = None) -> str:
    del curr_date
    return _format_kr_broker_and_flow(ticker)


def get_domestic_futureoption_market_summary(ticker: str, curr_date: Optional[str] = None) -> str:
    del ticker, curr_date
    payload = _get_open_trading_api_kr_domestic_future_summary() or {}
    quote = payload.get("quote") if isinstance(payload.get("quote"), dict) else {}
    orderbook = payload.get("orderbook") if isinstance(payload.get("orderbook"), dict) else {}
    open_interest = payload.get("open_interest") if isinstance(payload.get("open_interest"), dict) else {}
    oi_summary = open_interest.get("summary") if isinstance(open_interest.get("summary"), dict) else {}
    oi_rows = _list_output_rows(open_interest.get("rows"))

    if not quote and not orderbook and not oi_summary and not oi_rows:
        return (
            "## Official KIS domestic futures summary\n\n"
            "- Status: KIS KOSPI200 futures quote is currently unavailable.\n"
            "- Note: unsupported order-book/open-interest fields are not filled from LS.\n"
        ).strip()

    lines = ["## Official KIS domestic futures summary", ""]
    lines.append("- Source: open-trading-api -> KIS FHMIF10000000")
    lines.append(f"- Contract: {_safe_scalar(payload.get('contract'))} (gateway-selected contract)")

    if quote:
        lines.append("")
        lines.append("### Futures quote")
        lines.append(
            f"- Name / price: {_first_present_value(quote, ('hname',))} / "
            f"{_first_present_value(quote, ('price',))}"
        )
        lines.append(
            f"- Change / rate: {_first_present_value(quote, ('change',))} / "
            f"{_first_present_value(quote, ('diff',))}%"
        )
        lines.append(
            f"- Volume / open interest / OI change: {_first_present_value(quote, ('volume',))} / "
            f"{_first_present_value(quote, ('mgjv',))} / {_first_present_value(quote, ('mgjvdiff',))}"
        )
        lines.append(
            f"- KOSPI200 / basis: {_first_present_value(quote, ('kospijisu',))} / "
            f"{_first_present_value(quote, ('basis',))}"
        )

    if orderbook:
        lines.append("")
        lines.append("### Five-level order book")
        for level in range(1, 6):
            lines.append(
                f"- L{level}: bid {_first_present_value(orderbook, (f'bidho{level}',))} x "
                f"{_first_present_value(orderbook, (f'bidrem{level}',))} | ask "
                f"{_first_present_value(orderbook, (f'offerho{level}',))} x "
                f"{_first_present_value(orderbook, (f'offerrem{level}',))}"
            )

    if oi_summary or oi_rows:
        lines.append("")
        lines.append("### Open-interest trend")
        lines.append(
            f"- Current OI / change: {_first_present_value(oi_summary, ('openyak',))} / "
            f"{_first_present_value(oi_rows[-1] if oi_rows else {}, ('openupdn',))}"
        )
        for row in oi_rows[-3:]:
            lines.append(
                f"- {_first_present_value(row, ('dt',))}: close={_first_present_value(row, ('close',))}, "
                f"OI={_first_present_value(row, ('closeopenyak',))}, change={_first_present_value(row, ('openupdn',))}"
            )
    return "\n".join(lines).strip()


def get_short_interest_data(ticker: str, curr_date: Optional[str] = None) -> str:
    stock_code = stock_code_from_ticker(ticker)
    payload = _get_open_trading_api_kr_short_loan(ticker, curr_date) or {}
    short_rows = _recent_rows(_list_output_rows(payload.get("short_sale_rows")), ("date",))
    loan_rows = _recent_rows(_list_output_rows(payload.get("loan_rows")), ("date",))

    if short_rows or loan_rows:
        lines = [f"## Official KIS short-selling / securities-lending summary for {ticker}", ""]
        lines.append("- Source: open-trading-api -> KIS FHPST04830000/HHPST074500C0")
        if short_rows:
            lines.extend(["", "### Selected-stock daily short-selling trend"])
            for row in short_rows:
                lines.append(
                    f"- {_safe_scalar(row.get('date'))}: volume={_safe_scalar(row.get('gm_vo'))}, "
                    f"value={_safe_scalar(row.get('gm_va'))}, ratio={_safe_scalar(row.get('gm_per'))}%, "
                    f"average={_safe_scalar(row.get('gm_avg'))}"
                )
        if loan_rows:
            lines.extend(["", "### Selected-stock daily securities-lending trend"])
            for row in loan_rows:
                lines.append(
                    f"- {_safe_scalar(row.get('date'))}: new={_safe_scalar(row.get('upvolume'))}, "
                    f"repaid={_safe_scalar(row.get('dnvolume'))}, balance={_safe_scalar(row.get('tovolume'))}, "
                    f"change={_safe_scalar(row.get('tovoldif'))}, value={_safe_scalar(row.get('tovalue'))}"
                )
        lines.append("")
        lines.append("- Market-wide short-sale ranking is intentionally unsupported; these are selected-stock histories only.")
        return "\n".join(lines).strip()

    iframe_url = f"https://data.krx.co.kr/comm/srt/srtLoader/index.cmd?screenId=MDCSTAT300&isuCd={stock_code}"
    return (
        f"## Korean short-selling data for {ticker}\n\n"
        "- Source: KIS selected-stock short-selling / securities-lending unavailable; KRX reference page only\n"
        f"- Direct page: https://finance.naver.com/item/short_trade.naver?code={stock_code}\n"
        f"- KRX embedded source: {iframe_url}\n"
        "- Status: public HTML exposes the short-selling page and official iframe location, but a stable server-rendered table was not available in this project from that iframe without the browser-side interaction layer.\n"
    )


# 병합 블록을 다시 섹션 단위로 쪼갤 때 쓰는 헤딩 접두사. 이 모듈이 헤딩을 만들므로
# 여기 상수와 생성부가 같이 움직인다. 소비자(kr_builder)는 이 상수로만 분해한다.
ORDER_BOOK_HEADING = "## Full 10-level order-book snapshot"
DERIVATIVES_HEADINGS = (
    "## Options chain analysis",
    "## Official KIS domestic futures summary",
    "## KRX derivatives daily snapshot",
)
SHORT_LOAN_HEADINGS = (
    "## Official KIS short-selling / securities-lending summary",
    "## Korean short-selling data",
)


def split_microstructure_sections(block: str) -> dict[str, str]:
    """병합된 microstructure 블록을 ``## `` 헤딩 단위로 분해한다.

    ``get_market_microstructure_overview`` 가 6개 하위 블록을 빈 줄 두 개로 이어
    붙이므로, 소비자가 필요한 섹션만 골라 쓸 수 있게 되돌린다. 헤딩이 없는
    앞부분은 ``""`` 키에 담는다.
    """
    sections: dict[str, str] = {}
    current = ""
    buffer: list[str] = []
    for line in str(block or "").split("\n"):
        if line.startswith("## "):
            if buffer:
                sections[current] = "\n".join(buffer).strip()
            current = line.strip()
            buffer = [line]
        else:
            buffer.append(line)
    if buffer:
        sections[current] = "\n".join(buffer).strip()
    # 헤딩 없는 앞부분은 ``""`` 키로 남긴다. 어댑터가 오류 플레이스홀더
    # (``<orderbook unavailable: ...>``)를 헤딩 없이 내보낼 수 있으므로,
    # 여기서 버리면 그 정보가 통째로 사라진다.
    return {k: v for k, v in sections.items() if v}


def select_microstructure_sections(
    block: str,
    *,
    include: tuple[str, ...] | None = None,
    exclude: tuple[str, ...] | None = None,
) -> str:
    """헤딩 접두사로 섹션을 골라 다시 이어 붙인다(원래 순서 유지)."""
    picked = []
    for heading, body in split_microstructure_sections(block).items():
        if not heading:
            # 헤딩 없는 조각: 제외 목록에 걸릴 수 없으므로 exclude 모드에서는 남기고,
            # include 모드에서는 어떤 접두사와도 매칭되지 않으므로 버린다.
            if include is None:
                picked.append(body)
            continue
        if include is not None and not any(heading.startswith(p) for p in include):
            continue
        if exclude is not None and any(heading.startswith(p) for p in exclude):
            continue
        picked.append(body)
    return "\n\n".join(picked).strip()


def get_market_microstructure_overview(
    ticker: str,
    curr_date: Optional[str] = None,
    *,
    timeout_seconds: float = 30.0,
) -> str:
    """국장 미시구조 레그를 고정 순서로 모으되 총 시간 예산 안에서 반환한다.

    이 예산은 반드시 이 callable 내부에 있어야 한다. 상위 `run_named_tasks`에서
    future에 timeout을 걸어도 executor context manager가 `shutdown(wait=True)`로
    느린 yfinance 스레드를 끝까지 기다려 실제 응답 시간은 줄지 않기 때문이다.
    예산 소진 시 아직 실행 중인 스레드는 강제 종료할 수 없으므로 새 작업을 취소하고
    `shutdown(wait=False)`로 응답만 먼저 돌려준다. 각 네트워크 어댑터의 자체 timeout이
    남은 스레드의 수명을 제한한다.
    """
    task_specs = [
        ("orderbook", get_realtime_quote_orderbook),
        ("options", get_options_chain_analysis),
        ("official_futureoption", get_domestic_futureoption_market_summary),
        ("official_derivatives", get_derivatives_daily_snapshot_krx),
        ("broker_flow", get_institutional_broker_flow),
        ("short_interest", get_short_interest_data),
    ]
    rendered_blocks: dict[str, str] = {}
    executor = ThreadPoolExecutor(max_workers=len(task_specs))
    future_map = {
        name: executor.submit(func, ticker, curr_date)
        for name, func in task_specs
    }
    deadline = time.monotonic() + max(0.001, float(timeout_seconds))
    budget_exhausted = False
    try:
        for name, future in future_map.items():
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                rendered_blocks[name] = f"<{name} unavailable: TimeBudgetExceeded>"
                budget_exhausted = True
                break
            try:
                rendered_blocks[name] = str(future.result(timeout=remaining) or "").strip()
            except FutureTimeoutError:
                rendered_blocks[name] = f"<{name} unavailable: TimeBudgetExceeded>"
                budget_exhausted = True
                break
            except Exception as exc:
                rendered_blocks[name] = f"<{name} unavailable: {type(exc).__name__}>"
    finally:
        if budget_exhausted:
            for future in future_map.values():
                future.cancel()
            executor.shutdown(wait=False, cancel_futures=True)
        else:
            executor.shutdown(wait=True)

    if budget_exhausted:
        # 예산 시점에 이미 끝난 뒤쪽 레그는 0초로 회수한다. 실행 중/취소된 레그는
        # 같은 명시적 사유를 넣어 결과 순서와 source 상태를 결정적으로 유지한다.
        for name, future in future_map.items():
            if name in rendered_blocks:
                continue
            if future.done() and not future.cancelled():
                try:
                    rendered_blocks[name] = str(future.result(timeout=0) or "").strip()
                    continue
                except Exception as exc:
                    rendered_blocks[name] = f"<{name} unavailable: {type(exc).__name__}>"
                    continue
            rendered_blocks[name] = f"<{name} unavailable: TimeBudgetExceeded>"

    ordered_blocks = [
        rendered_blocks.get(name, "").strip()
        for name, _ in task_specs
        if rendered_blocks.get(name, "").strip()
    ]
    return "\n\n".join(ordered_blocks).strip()


__all__ = [
    "ORDER_BOOK_HEADING",
    "DERIVATIVES_HEADINGS",
    "SHORT_LOAN_HEADINGS",
    "split_microstructure_sections",
    "select_microstructure_sections",
    "get_domestic_price_snapshot_ls",
    "get_domestic_futureoption_market_summary",
    "get_market_microstructure_overview",
    "get_short_interest_data",
]
