"""Cross-market advanced data helpers for US and Korea equity analysis."""

from __future__ import annotations

from datetime import datetime
from io import BytesIO, StringIO
import os
import re
from typing import Any, Dict, List, Optional
from zoneinfo import ZoneInfo

import pandas as pd
import requests
import yfinance as yf

from tradingagents.dataflows.korea_sources import (
    _DEFAULT_HEADERS,
    _fetch_text,
    _normalize_text,
    _stock_code_from_ticker,
)
from tradingagents.dataflows.alpha_vantage_transport import (
    is_alpha_vantage_rate_limit_payload,
    send_alpha_vantage_request,
)
from tradingagents.dataflows.market_profile import is_korean_market_ticker
from tradingagents.dataflows.opendart import get_recent_periodic_report_body_dart, get_prioritized_note_sections_dart
from tradingagents.dataflows.sec_sources import (
    get_latest_sec_filing_body,
    get_latest_sec_10k_10q_note_sections,
)
from tradingagents.dataflows.stockstats_utils import yf_retry
from tradingagents.dataflows.symbol_utils import normalize_symbol
from tradingagents.context_service import fetch_context_bundle


def _flatten_columns(df: pd.DataFrame) -> List[str]:
    flattened: List[str] = []
    for col in df.columns:
        if isinstance(col, tuple):
            flattened.append(" ".join(str(part) for part in col if part and str(part) != "nan").strip())
        else:
            flattened.append(str(col).strip())
    return flattened


def _candidate_quarters(curr_date: Optional[str], *, count: int = 8) -> List[str]:
    base = datetime.strptime(curr_date, "%Y-%m-%d") if curr_date else datetime.now()
    quarter = ((base.month - 1) // 3) + 1
    year = base.year
    labels: List[str] = []
    for _ in range(count):
        labels.append(f"{year}Q{quarter}")
        quarter -= 1
        if quarter == 0:
            quarter = 4
            year -= 1
    return labels


# Cross-service NOTE: _safe_scalar, _safe_int, _safe_float, _flatten_columns,
# _normalize_open_trading_api_base_url have identical implementations in
# context-service/service/providers/adapters/kr_microstructure.py.
# Keep both in sync when modifying.
def _safe_scalar(value: Any) -> str:
    if value is None:
        return "-"
    if isinstance(value, float):
        if pd.isna(value):
            return "-"
        return f"{value}"
    return str(value)


def _canonical_yf_symbol(ticker: str) -> str:
    """Resolve ``ticker`` to the Yahoo symbol the rest of the pipeline prices.

    This module used to hand ``ticker.upper()` straight to yfinance, so a
    broker-style symbol the CLI/web layer happily accepts (``BTCUSD``,
    ``XAUUSD``) reached Yahoo unresolved and came back empty, while every other
    yfinance entry point routes through the shared ``normalize_symbol``.

    The mapping is purely syntactic and a no-op for plain equities and for
    Korean tickers (6-digit codes, ``.KS``/``.KQ``), whose exact spelling the KR
    sources key off. Fail-open: an unmappable value falls back to upper-casing.
    """
    raw = (ticker or "").strip().upper()
    if not raw:
        return raw
    try:
        return normalize_symbol(raw) or raw
    except Exception:
        return raw


def _yf_ticker(ticker: str) -> "yf.Ticker":
    """yfinance handle for ``ticker`` on its canonical Yahoo symbol."""
    return yf.Ticker(_canonical_yf_symbol(ticker))


def _row_value(row: Any, *names: str) -> Any:
    """First non-empty value among ``names`` in a pandas row.

    yfinance renames these columns between schema generations (``ToGrade`` vs
    ``To Grade``), so call sites list every spelling they accept instead of
    silently rendering ``None`` when the frame uses the other one.
    """
    for name in names:
        try:
            value = row.get(name)
        except Exception:
            continue
        if value is None:
            continue
        try:
            if pd.isna(value):
                continue
        except (TypeError, ValueError):
            pass
        if isinstance(value, str) and not value.strip():
            continue
        return value
    return None


def _price_target(row: Any, column: str) -> Any:
    """Price target from ``column``, treating yfinance's ``0.0`` as "unset".

    A broker initiating coverage has no prior target and yfinance reports it as
    ``0.0``; printing that verbatim would tell the LLM the analyst moved a $0
    target.
    """
    value = _row_value(row, column)
    # `_safe_float` 는 파싱 실패에도 0.0 을 돌려주므로 그것만으로는 "0 이라서 미설정"과
    # "숫자가 아니라 못 읽음"을 구분하지 못한다. 후자는 값을 그대로 보여줘야 한다.
    numeric_zero = isinstance(value, (int, float)) and not isinstance(value, bool) and float(value) == 0.0
    if value is None or numeric_zero:
        return None
    return value


def _format_broker_action_lines(frame: Any, *, limit: int = 5) -> List[str]:
    """Render ``Ticker.upgrades_downgrades`` rows.

    Schema (verified against yfinance 1.5.2): a DatetimeIndex named
    ``GradeDate`` plus ``Firm``/``ToGrade``/``FromGrade``/``Action`` and the
    ``priceTargetAction``/``currentPriceTarget``/``priorPriceTarget`` trio.
    Reading a ``Date`` column after ``reset_index()`` therefore yielded ``None``
    on every row. Rows with no firm, grade or action at all are dropped so an
    all-empty table renders no section instead of feeding the LLM placeholders.
    """
    if frame is None or getattr(frame, "empty", True):
        return []
    try:
        table = frame.reset_index().head(limit)
    except Exception:
        return []

    lines: List[str] = []
    for _, row in table.iterrows():
        graded_at = _row_value(row, "GradeDate", "Date", "index")
        firm = _row_value(row, "Firm", "firm")
        action = _row_value(row, "Action", "action")
        from_grade = _row_value(row, "FromGrade", "From Grade", "fromGrade")
        to_grade = _row_value(row, "ToGrade", "To Grade", "toGrade")
        if firm is None and to_grade is None and action is None:
            continue

        line = (
            f"- {_safe_scalar(graded_at)}: {_safe_scalar(firm)} | "
            f"action={_safe_scalar(action)} | "
            f"from={_safe_scalar(from_grade)} -> to={_safe_scalar(to_grade)}"
        )
        prior_target = _price_target(row, "priorPriceTarget")
        current_target = _price_target(row, "currentPriceTarget")
        if prior_target is not None or current_target is not None:
            line += f" | target={_safe_scalar(prior_target)} -> {_safe_scalar(current_target)}"
        lines.append(line)
    return lines


_RECOMMENDATION_TREND_COLUMNS = ("strongBuy", "buy", "hold", "sell", "strongSell")


def _format_recommendation_lines(frame: Any, *, limit: int = 5) -> List[str]:
    """Render ``Ticker.recommendations``.

    Modern yfinance returns the ``recommendationTrend`` aggregate — columns
    ``period``/``strongBuy``/``buy``/``hold``/``sell``/``strongSell`` over a
    RangeIndex, newest period first — not the legacy per-firm grade log. Reading
    ``Firm``/``To Grade``/``Action`` off it produced a
    ``- 0: firm=None | to=None | from=None | action=None`` line per row. Older
    builds (and vendored fixtures) still hand back the per-firm shape, so fall
    back to the broker-action renderer when the trend columns are absent.
    """
    if frame is None or getattr(frame, "empty", True):
        return []

    columns = set(getattr(frame, "columns", []))
    if not columns & set(_RECOMMENDATION_TREND_COLUMNS):
        return _format_broker_action_lines(frame, limit=limit)

    lines: List[str] = []
    for index, row in frame.head(limit).iterrows():
        counts = [
            (column, _row_value(row, column))
            for column in _RECOMMENDATION_TREND_COLUMNS
        ]
        counts = [(column, value) for column, value in counts if value is not None]
        if not counts:
            continue
        period = _row_value(row, "period") or index
        rendered = ", ".join(f"{column}={_safe_scalar(value)}" for column, value in counts)
        total = _safe_int(sum(_safe_float(value) for _, value in counts))
        lines.append(f"- {_safe_scalar(period)}: {rendered} (total={_safe_scalar(total)})")
    return lines


def _extract_pdf_excerpt(url: str, *, pages: int = 2, char_limit: int = 2200) -> str:
    try:
        from pypdf import PdfReader
    except Exception:
        return "<PDF text extraction unavailable: pypdf not installed>"

    try:
        response = requests.get(url, headers=_DEFAULT_HEADERS, timeout=30)
        response.raise_for_status()
        reader = PdfReader(BytesIO(response.content))
    except Exception as exc:
        return f"<PDF fetch unavailable: {type(exc).__name__}>"

    fragments: List[str] = []
    for page in reader.pages[:pages]:
        try:
            page_text = _normalize_text(page.extract_text() or "")
        except Exception:
            continue
        if page_text:
            fragments.append(page_text)

    text = "\n".join(fragments).strip()
    if not text:
        return "<PDF text extraction returned no readable text>"
    return text[:char_limit]


def _safe_int(value: Any) -> int:
    if value is None:
        return 0
    try:
        text = str(value).replace(",", "").strip()
        if not text:
            return 0
        return int(float(text))
    except Exception:
        return 0


def _safe_float(value: Any) -> float:
    if value is None:
        return 0.0
    try:
        text = str(value).replace(",", "").strip()
        if not text:
            return 0.0
        return float(text)
    except Exception:
        return 0.0


def get_options_chain_analysis(ticker: str, curr_date: Optional[str] = None, *, expiries_limit: int = 2) -> str:
    try:
        ticker_obj = _yf_ticker(ticker)
        expiries = list(yf_retry(lambda: ticker_obj.options) or [])
    except Exception as exc:
        return f"<options chain unavailable: {type(exc).__name__}>"

    if not expiries:
        return f"<options chain unavailable: no listed options found for {ticker}>"

    lines = [f"## Options chain analysis for {ticker}", ""]
    parsed = 0
    for expiry in expiries[:expiries_limit]:
        try:
            chain = yf_retry(lambda expiry=expiry: ticker_obj.option_chain(expiry))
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


def _extract_orderbook_markdown(block: str) -> str:
    match = re.search(
        r"(?ms)^(## (?:Full 10-level order-book snapshot|US order-book snapshot).*?)(?=^## |\Z)",
        str(block or ""),
    )
    return match.group(1).strip() if match else ""


def _render_orderbook_card(bundle: Dict[str, Any]) -> str:
    for card in bundle.get("market_summary_cards") or []:
        if not isinstance(card, dict):
            continue
        for section in card.get("sections") or []:
            if not isinstance(section, dict):
                continue
            title = str(section.get("title") or "").strip()
            if "order-book" not in title.lower() and "order book" not in title.lower():
                continue
            lines = [f"## {title}", ""]
            source = str(section.get("source") or "").strip()
            if source:
                lines.append(f"- Source: {source}")
            for metric in section.get("metrics") or []:
                if isinstance(metric, dict):
                    lines.append(f"- {metric.get('label')}: {metric.get('value')}")
            for item in section.get("items") or []:
                lines.append(f"- {item}")
            ladder = [row for row in section.get("ladder_rows") or [] if isinstance(row, dict)]
            if ladder:
                lines.extend(["", "### Order-book ladder"])
                for row in ladder:
                    lines.append(
                        f"- {row.get('level')}: bid {row.get('bid_price')} x {row.get('bid_volume')} | "
                        f"ask {row.get('ask_price')} x {row.get('ask_volume')}"
                    )
            for note in section.get("notes") or []:
                lines.append(f"- Note: {note}")
            return "\n".join(lines).strip()
    return ""


def get_realtime_quote_orderbook(ticker: str, curr_date: Optional[str] = None) -> str:
    """Read the single context-service LS/store market-data contract.

    The bundle-only graph normally receives this block before analyst execution. This
    compatibility tool deliberately reuses the same contract instead of owning another
    broker REST/WS implementation or falling through to a different quote provider.
    """
    market = "kr" if is_korean_market_ticker(ticker) else "us"
    zone = ZoneInfo("Asia/Seoul" if market == "kr" else "America/New_York")
    analysis_date = curr_date or datetime.now(zone).date().isoformat()
    bundle = fetch_context_bundle(
        ticker=ticker,
        market_profile=market,
        analysis_date=analysis_date,
        scope="market",
    )
    if not isinstance(bundle, dict):
        return "<quote / order-book snapshot unavailable: context-service market bundle failed>"

    market_blocks = (bundle.get("analyst_blocks") or {}).get("market") or {}
    if isinstance(market_blocks, dict):
        block = str(
            market_blocks.get("orderbook_summary")
            or market_blocks.get("microstructure_block")
            or ""
        )
        orderbook = _extract_orderbook_markdown(block)
        if orderbook:
            return orderbook
    orderbook = _render_orderbook_card(bundle)
    if orderbook:
        return orderbook
    return "<quote / order-book snapshot unavailable: LS/store context contains no usable order book>"


def _format_kr_broker_and_flow(ticker: str) -> str:
    stock_code = _stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<institutional / broker flow unavailable: unsupported ticker format {ticker}>"

    try:
        html_text = _fetch_text(f"https://finance.naver.com/item/frgn.naver?code={stock_code}")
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


def _format_us_institutional_and_broker_flow(ticker: str) -> str:
    ticker_obj = _yf_ticker(ticker)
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
    action_lines = _format_broker_action_lines(upgrades)
    if action_lines:
        found = True
        lines.append("### Recent broker actions")
        lines.extend(action_lines)
        lines.append("")

    try:
        recommendations = yf_retry(lambda: ticker_obj.recommendations)
    except Exception:
        recommendations = None
    trend_lines = _format_recommendation_lines(recommendations)
    if trend_lines:
        found = True
        lines.append("### Analyst recommendation trend")
        lines.extend(trend_lines)
        lines.append("")

    if not found:
        return f"<institutional / broker flow unavailable: no yfinance institutional or broker-action tables found for {ticker}>"
    return "\n".join(lines).strip()


def get_institutional_broker_flow(ticker: str, curr_date: Optional[str] = None) -> str:
    if is_korean_market_ticker(ticker):
        return _format_kr_broker_and_flow(ticker)
    return _format_us_institutional_and_broker_flow(ticker)


def get_short_interest_data(ticker: str, curr_date: Optional[str] = None) -> str:
    if is_korean_market_ticker(ticker):
        stock_code = _stock_code_from_ticker(ticker)
        iframe_url = f"https://data.krx.co.kr/comm/srt/srtLoader/index.cmd?screenId=MDCSTAT300&isuCd={stock_code}"
        return (
            f"## Korean short-selling data for {ticker}\n\n"
            "- Source: KRX short-selling page embedded by Naver Finance\n"
            f"- Direct page: https://finance.naver.com/item/short_trade.naver?code={stock_code}\n"
            f"- KRX embedded source: {iframe_url}\n"
            "- Status: public HTML exposes the short-selling page and official iframe location, but a stable server-rendered table was not available in this project from that iframe without the browser-side interaction layer.\n"
        )

    try:
        info = yf_retry(lambda: _yf_ticker(ticker).info)
    except Exception as exc:
        return f"<short-interest data unavailable: {type(exc).__name__}>"

    lines = [f"## Short-interest data for {ticker}", ""]
    for label, value in (
        ("Shares short", info.get("sharesShort")),
        ("Shares short prior month", info.get("sharesShortPriorMonth")),
        ("Short ratio", info.get("shortRatio")),
        ("Short percent of float", info.get("shortPercentOfFloat")),
        ("Short percent of shares outstanding", info.get("sharesPercentSharesOut")),
        ("Date short interest", info.get("dateShortInterest")),
    ):
        if value is not None:
            lines.append(f"- {label}: {value}")
    if len(lines) == 2:
        return f"<short-interest data unavailable: no short-interest fields found for {ticker}>"
    return "\n".join(lines).strip()


def get_broker_reports(ticker: str, curr_date: Optional[str] = None, *, limit: int = 3) -> str:
    if is_korean_market_ticker(ticker):
        stock_code = _stock_code_from_ticker(ticker)
        if not stock_code:
            return f"<broker reports unavailable: unsupported ticker format {ticker}>"

        try:
            html_text = _fetch_text(
                f"https://finance.naver.com/research/company_list.naver?searchType=itemCode&itemCode={stock_code}&page=1"
            )
        except Exception as exc:
            return f"<broker reports unavailable: {type(exc).__name__}>"

        rows = re.findall(r"<tr>(.*?)</tr>", html_text, flags=re.S)
        parsed = 0
        lines = [f"## Korean broker research reports for {ticker}", ""]
        for row in rows:
            if "company_read.naver" not in row or ".pdf" not in row:
                continue
            company_match = re.search(r'class="stock_item">([^<]+)</a>', row)
            title_match = re.search(r'company_read\.naver\?[^"]+">([^<]+)</a>', row)
            broker_match = re.search(r"</a></td>\s*<td>([^<]+)</td>", row)
            pdf_match = re.search(r'href="(https://stock\.pstatic\.net/stock-research/company/[^"]+\.pdf)"', row)
            date_match = re.search(r'<td class="date" style="padding-left:5px">([^<]+)</td>', row)
            views_match = re.findall(r'<td class="date">([^<]+)</td>', row)
            if not title_match or not pdf_match:
                continue

            pdf_url = pdf_match.group(1)
            excerpt = _extract_pdf_excerpt(pdf_url)
            lines.append(f"### {_normalize_text(title_match.group(1))}")
            if company_match:
                lines.append(f"- Company: {_normalize_text(company_match.group(1))}")
            if broker_match:
                lines.append(f"- Broker: {_normalize_text(broker_match.group(1))}")
            if date_match:
                lines.append(f"- Date: {_normalize_text(date_match.group(1))}")
            if views_match:
                lines.append(f"- Views: {_normalize_text(views_match[-1])}")
            lines.append(f"- PDF: {pdf_url}")
            lines.append(f"- Original-text excerpt: {excerpt}")
            lines.append("")
            parsed += 1
            if parsed >= limit:
                break

        if parsed == 0:
            return f"<broker reports unavailable: no parseable Naver research rows found for {ticker}>"
        return "\n".join(lines).strip()

    ticker_obj = _yf_ticker(ticker)
    lines = [f"## US broker research coverage for {ticker}", ""]
    lines.append(
        "- Status: full original sell-side report text is not exposed from a stable free public source in this project."
    )
    lines.append(
        "- Fallback: recent broker actions and recommendation changes are provided below. "
        "If you want true original US broker report text, we should wire a premium research vendor next."
    )
    lines.append("")
    try:
        upgrades = yf_retry(lambda: ticker_obj.upgrades_downgrades)
    except Exception:
        upgrades = None
    action_lines = _format_broker_action_lines(upgrades)
    if action_lines:
        lines.append("### Recent broker actions")
        lines.extend(action_lines)
        lines.append("")
    try:
        recs = yf_retry(lambda: ticker_obj.recommendations)
    except Exception:
        recs = None
    trend_lines = _format_recommendation_lines(recs)
    if trend_lines:
        lines.append("### Analyst recommendation trend")
        lines.extend(trend_lines)
    return "\n".join(lines).strip()


def get_earnings_call_transcript(ticker: str, curr_date: Optional[str] = None) -> str:
    if is_korean_market_ticker(ticker):
        return (
            f"## Earnings call / management commentary for {ticker}\n\n"
            "- Status: a standardized public Korea earnings-call transcript feed is not configured in this project.\n"
            "- Fallback: official filing narrative from OpenDART periodic reports is provided below.\n\n"
            + get_recent_periodic_report_body_dart(ticker, curr_date, max_headings=6, max_paragraphs=10)
        )

    api_key = os.getenv("ALPHA_VANTAGE_API_KEY", "").strip()
    if api_key:
        for quarter in _candidate_quarters(curr_date):
            try:
                response = send_alpha_vantage_request(
                    function_name="EARNINGS_CALL_TRANSCRIPT",
                    params={
                        "function": "EARNINGS_CALL_TRANSCRIPT",
                        "symbol": ticker.upper(),
                        "quarter": quarter,
                        "apikey": api_key,
                    },
                    headers=_DEFAULT_HEADERS,
                    timeout=30,
                )
                payload = response.json()
            except Exception:
                continue

            if not payload:
                continue
            if is_alpha_vantage_rate_limit_payload(payload):
                break
            if isinstance(payload, dict) and (
                payload.get("Information") or payload.get("Note")
            ):
                continue
            transcript_lines: List[str] = [
                f"## Earnings call transcript for {ticker}",
                f"- Quarter: {quarter}",
                "",
            ]

            if isinstance(payload, dict):
                for key in ("symbol", "quarter", "date", "time", "sentiment"):
                    if payload.get(key):
                        transcript_lines.append(f"- {key}: {payload.get(key)}")
                transcript_body = payload.get("transcript") or payload.get("content") or payload.get("text")
                if isinstance(transcript_body, str) and transcript_body.strip():
                    transcript_lines.append("")
                    transcript_lines.append("### Transcript excerpt")
                    transcript_lines.append(transcript_body.strip()[:4000])
                    return "\n".join(transcript_lines).strip()
                entries = payload.get("transcript") if isinstance(payload.get("transcript"), list) else None
                if entries:
                    transcript_lines.append("")
                    transcript_lines.append("### Transcript excerpt")
                    for entry in entries[:30]:
                        if not isinstance(entry, dict):
                            continue
                        speaker = entry.get("speaker") or entry.get("role") or "Speaker"
                        text = _normalize_text(str(entry.get("content") or entry.get("text") or ""))
                        if text:
                            transcript_lines.append(f"- {speaker}: {text[:300]}")
                    return "\n".join(transcript_lines).strip()

        return (
            f"## Earnings call transcript for {ticker}\n\n"
            "- Status: Alpha Vantage transcript endpoint was queried but no recent quarter transcript was returned.\n"
            "- Fallback: official SEC filing narrative is provided below.\n\n"
            + get_latest_sec_filing_body(ticker, curr_date, form_types=("8-K", "10-Q", "10-K"), max_headings=6, max_paragraphs=8)
        )

    return (
        f"## Earnings call transcript for {ticker}\n\n"
        "- Status: ALPHA_VANTAGE_API_KEY is not configured, so the dedicated transcript feed is unavailable.\n"
        "- Fallback: official SEC filing narrative is provided below.\n\n"
        + get_latest_sec_filing_body(ticker, curr_date, form_types=("8-K", "10-Q", "10-K"), max_headings=6, max_paragraphs=8)
    )


def get_official_filing_body(ticker: str, curr_date: Optional[str] = None) -> str:
    if is_korean_market_ticker(ticker):
        return get_recent_periodic_report_body_dart(ticker, curr_date)
    return get_latest_sec_filing_body(ticker, curr_date)


def get_official_note_sections(ticker: str, curr_date: Optional[str] = None) -> str:
    if is_korean_market_ticker(ticker):
        return get_prioritized_note_sections_dart(ticker, curr_date)
    return get_latest_sec_10k_10q_note_sections(ticker, curr_date)


def get_market_microstructure_overview(ticker: str, curr_date: Optional[str] = None) -> str:
    return "\n\n".join(
        [
            get_realtime_quote_orderbook(ticker, curr_date),
            get_options_chain_analysis(ticker, curr_date),
            get_institutional_broker_flow(ticker, curr_date),
            get_short_interest_data(ticker, curr_date),
        ]
    ).strip()


def get_fundamental_deep_dive_bundle(ticker: str, curr_date: Optional[str] = None) -> str:
    return "\n\n".join(
        [
            get_official_filing_body(ticker, curr_date),
            get_official_note_sections(ticker, curr_date),
            get_earnings_call_transcript(ticker, curr_date),
            get_broker_reports(ticker, curr_date),
        ]
    ).strip()
