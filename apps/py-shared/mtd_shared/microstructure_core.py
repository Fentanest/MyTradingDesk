"""Pure microstructure rendering shared by KR/US market-data adapters.

Contains no HTTP or data-source fetches: callers supply fetched option-chain
frames, Naver HTML tables, or parsed PDF readers.
"""

from __future__ import annotations

from collections.abc import Callable, Iterable, Mapping
from typing import Any

from .yfinance_utils import flatten_columns, safe_scalar


def _column_sum(frame: Any, column: str) -> int:
    if getattr(frame, "empty", True):
        return 0
    series = frame.get(column)
    if series is None:
        return 0
    return int(series.fillna(0).sum())


def _top_strikes(frame: Any) -> list[dict[str, str]]:
    if getattr(frame, "empty", True):
        return []
    top = frame.sort_values(
        ["openInterest", "volume"], ascending=False
    ).head(3)
    rows: list[dict[str, str]] = []
    for _, row in top.iterrows():
        rows.append(
            {
                "strike": safe_scalar(row.get("strike")),
                "oi": safe_scalar(row.get("openInterest")),
                "volume": safe_scalar(row.get("volume")),
                "iv": safe_scalar(row.get("impliedVolatility")),
            }
        )
    return rows


def compute_options_chain_summary(calls: Any, puts: Any) -> dict[str, Any]:
    """Compute OI/volume totals, put-call ratio, and top strikes for one expiry."""
    call_oi = _column_sum(calls, "openInterest")
    put_oi = _column_sum(puts, "openInterest")
    call_volume = _column_sum(calls, "volume")
    put_volume = _column_sum(puts, "volume")
    pcr = round((put_oi / call_oi), 3) if call_oi else "-"
    return {
        "call_oi": call_oi,
        "put_oi": put_oi,
        "call_volume": call_volume,
        "put_volume": put_volume,
        "put_call_oi_ratio": pcr,
        "top_calls": _top_strikes(calls),
        "top_puts": _top_strikes(puts),
    }


def format_options_chain_analysis(
    ticker: str,
    expiry_summaries: Iterable[tuple[str, Mapping[str, Any]]],
) -> str:
    """Render option-chain markdown from precomputed expiry summaries."""
    lines = [f"## Options chain analysis for {ticker}", ""]
    parsed = 0
    for expiry, summary in expiry_summaries:
        lines.append(f"### Expiry {expiry}")
        lines.append(
            f"- Call OI / Put OI: {summary['call_oi']} / {summary['put_oi']}"
        )
        lines.append(
            f"- Call volume / Put volume: "
            f"{summary['call_volume']} / {summary['put_volume']}"
        )
        lines.append(
            f"- Put-call OI ratio: {summary['put_call_oi_ratio']}"
        )
        top_calls = list(summary.get("top_calls") or [])
        if top_calls:
            lines.append("- Top call strikes by OI:")
            for row in top_calls:
                lines.append(
                    f"  - strike={row['strike']}, oi={row['oi']}, "
                    f"vol={row['volume']}, iv={row['iv']}"
                )
        top_puts = list(summary.get("top_puts") or [])
        if top_puts:
            lines.append("- Top put strikes by OI:")
            for row in top_puts:
                lines.append(
                    f"  - strike={row['strike']}, oi={row['oi']}, "
                    f"vol={row['volume']}, iv={row['iv']}"
                )
        lines.append("")
        parsed += 1
    if parsed == 0:
        return (
            f"<options chain unavailable: option expiries exist but could not "
            f"be parsed for {ticker}>"
        )
    return "\n".join(lines).strip()


def format_kr_broker_and_flow(ticker: str, tables: Iterable[Any]) -> str:
    """Render Naver broker-ranking and foreign/institution history tables."""
    broker_table = None
    history_table = None
    for table in tables:
        flattened = flatten_columns(table)
        if any("매도상위" in col for col in flattened) and any(
            "매수상위" in col for col in flattened
        ):
            broker_table = table.copy()
        if any("기관" in col for col in flattened) and any(
            "외국인" in col for col in flattened
        ):
            history_table = table.copy()

    lines = [f"## Korean institutional / broker flow for {ticker}", ""]
    if broker_table is not None:
        broker_table.columns = flatten_columns(broker_table)
        broker_rows = broker_table.dropna(how="all").head(8)
        lines.append("### Broker ranking snapshot")
        for _, row in broker_rows.iterrows():
            sell_broker = safe_scalar(row.get("매도상위"))
            buy_broker = safe_scalar(row.get("매수상위"))
            if sell_broker == "-" and buy_broker == "-":
                continue
            lines.append(
                f"- Sell top: {sell_broker} ({safe_scalar(row.get('거래량'))}) | "
                f"Buy top: {buy_broker} ({safe_scalar(row.get('거래량.1'))})"
            )
        lines.append("")

    if history_table is not None:
        history_table.columns = flatten_columns(history_table)
        history_rows = history_table.dropna(how="all").head(5)
        lines.append("### Foreign / institution history")
        for _, row in history_rows.iterrows():
            date = safe_scalar(row.get("날짜 날짜"))
            close = safe_scalar(row.get("종가 종가"))
            inst = safe_scalar(row.get("기관 순매매량"))
            foreign = safe_scalar(row.get("외국인 순매매량"))
            holding = safe_scalar(row.get("외국인 보유율"))
            if date == "-":
                continue
            lines.append(
                f"- {date}: close={close}, institution net={inst}, "
                f"foreign net={foreign}, foreign holding={holding}"
            )
        lines.append("")

    if len(lines) == 2:
        return (
            "<institutional / broker flow unavailable: no parseable Naver "
            f"investor tables found for {ticker}>"
        )
    return "\n".join(lines).strip()


def extract_pdf_excerpt_text(
    reader: Any,
    *,
    pages: int = 1,
    char_limit: int = 1200,
    normalize: Callable[[str], str] | None = None,
) -> str:
    """Extract and normalize the first ``pages`` pages of a PDF reader."""
    normalize_fn = normalize or (lambda text: text)
    fragments: list[str] = []
    for page in reader.pages[:pages]:
        try:
            page_text = normalize_fn(page.extract_text() or "")
        except Exception:
            continue
        if page_text:
            fragments.append(page_text)

    text = "\n".join(fragments).strip()
    if not text:
        return "<PDF text extraction returned no readable text>"
    return text[:char_limit]


__all__ = [
    "compute_options_chain_summary",
    "extract_pdf_excerpt_text",
    "format_kr_broker_and_flow",
    "format_options_chain_analysis",
]
