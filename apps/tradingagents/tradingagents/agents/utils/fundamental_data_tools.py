from typing import Annotated, Literal

from langchain_core.tools import tool
from langgraph.prebuilt import InjectedState

from tradingagents.dataflows.advanced_market_data import (
    get_broker_reports as get_broker_reports_cross_market,
)
from tradingagents.dataflows.advanced_market_data import (
    get_earnings_call_transcript as get_earnings_call_transcript_cross_market,
)
from tradingagents.dataflows.advanced_market_data import (
    get_official_filing_body as get_official_filing_body_cross_market,
)
from tradingagents.dataflows.advanced_market_data import (
    get_official_note_sections as get_official_note_sections_cross_market,
)
from tradingagents.dataflows.date_window import as_of
from tradingagents.dataflows.interface import route_to_vendor
from tradingagents.dataflows.krx_openapi import get_listing_info_krx
from tradingagents.dataflows.market_profile import is_korean_market_ticker
from tradingagents.dataflows.opendart import (
    get_company_overview_dart,
    get_financial_statement_details_dart,
    get_recent_periodic_report_body_dart,
)
from tradingagents.dataflows.sec_sources import get_financial_statement_details_sec


def get_official_financial_statement_details_cross_market(
    ticker: str,
    curr_date: str | None = None,
) -> str:
    if is_korean_market_ticker(ticker):
        return get_financial_statement_details_dart(ticker, curr_date)
    return get_financial_statement_details_sec(ticker, curr_date)


@tool
def get_fundamentals(
    ticker: Annotated[str, "ticker symbol"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"],
    trade_date: Annotated[str, InjectedState("trade_date")] = "",
) -> str:
    """
    Retrieve comprehensive fundamental data for a given ticker symbol.
    Uses the configured fundamental_data vendor.
    Args:
        ticker (str): Ticker symbol of the company
        curr_date (str): Current date you are trading at, yyyy-mm-dd
    Returns:
        str: A formatted report containing comprehensive fundamental data
    """
    return route_to_vendor("get_fundamentals", ticker, as_of(curr_date, trade_date))


@tool
def get_balance_sheet(
    ticker: Annotated[str, "ticker symbol"],
    freq: Annotated[Literal["annual", "quarterly"], "reporting frequency"] = "quarterly",
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
    trade_date: Annotated[str, InjectedState("trade_date")] = "",
) -> str:
    """
    Retrieve balance sheet data for a given ticker symbol.
    Uses the configured fundamental_data vendor.
    Args:
        ticker (str): Ticker symbol of the company
        freq (str): Reporting frequency: annual/quarterly (default quarterly)
        curr_date (str): Current date you are trading at, yyyy-mm-dd
    Returns:
        str: A formatted report containing balance sheet data
    """
    return route_to_vendor("get_balance_sheet", ticker, freq, as_of(curr_date, trade_date))


@tool
def get_cashflow(
    ticker: Annotated[str, "ticker symbol"],
    freq: Annotated[Literal["annual", "quarterly"], "reporting frequency"] = "quarterly",
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
    trade_date: Annotated[str, InjectedState("trade_date")] = "",
) -> str:
    """
    Retrieve cash flow statement data for a given ticker symbol.
    Uses the configured fundamental_data vendor.
    Args:
        ticker (str): Ticker symbol of the company
        freq (str): Reporting frequency: annual/quarterly (default quarterly)
        curr_date (str): Current date you are trading at, yyyy-mm-dd
    Returns:
        str: A formatted report containing cash flow statement data
    """
    return route_to_vendor("get_cashflow", ticker, freq, as_of(curr_date, trade_date))


@tool
def get_income_statement(
    ticker: Annotated[str, "ticker symbol"],
    freq: Annotated[Literal["annual", "quarterly"], "reporting frequency"] = "quarterly",
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
    trade_date: Annotated[str, InjectedState("trade_date")] = "",
) -> str:
    """
    Retrieve income statement data for a given ticker symbol.
    Uses the configured fundamental_data vendor.
    Args:
        ticker (str): Ticker symbol of the company
        freq (str): Reporting frequency: annual/quarterly (default quarterly)
        curr_date (str): Current date you are trading at, yyyy-mm-dd
    Returns:
        str: A formatted report containing income statement data
    """
    return route_to_vendor("get_income_statement", ticker, freq, as_of(curr_date, trade_date))


@tool
def get_official_company_overview(
    ticker: Annotated[str, "ticker symbol, especially useful for Korea-listed stocks such as 005930.KS"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
) -> str:
    """
    Retrieve official company overview data from OpenDART.
    Particularly useful for Korea-listed equities when OPENDART_API_KEY is configured.
    """
    return get_company_overview_dart(ticker, curr_date)


@tool
def get_official_exchange_listing_info(
    ticker: Annotated[str, "ticker symbol, especially useful for Korea-listed stocks such as 005930.KS"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
) -> str:
    """
    Retrieve official KRX listing metadata for a Korea-listed equity.
    Useful for issue code, listing date, listed shares, and market classification.
    """
    return get_listing_info_krx(ticker, curr_date)


@tool
def get_official_financial_statement_details(
    ticker: Annotated[str, "ticker symbol across US or Korea markets"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
) -> str:
    """
    Retrieve detailed official financial statement line items.
    Korea uses OpenDART; US uses official SEC XBRL companyfacts data.
    """
    return get_official_financial_statement_details_cross_market(ticker, curr_date)


@tool
def get_latest_periodic_report_body(
    ticker: Annotated[str, "ticker symbol, especially useful for Korea-listed stocks such as 005930.KS"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
) -> str:
    """
    Retrieve a body-text snapshot from the latest periodic OpenDART filing.
    Useful for extracting narrative detail beyond summarized fundamentals.
    """
    return get_recent_periodic_report_body_dart(ticker, curr_date)


@tool
def get_official_filing_body(
    ticker: Annotated[str, "ticker symbol across US or Korea markets"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
) -> str:
    """
    Retrieve the latest official filing body snapshot.
    Korea uses OpenDART periodic reports; US uses official SEC EDGAR filings.
    """
    return get_official_filing_body_cross_market(ticker, curr_date)


@tool
def get_official_note_sections(
    ticker: Annotated[str, "ticker symbol across US or Korea markets"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
) -> str:
    """
    Retrieve prioritized filing-note sections after note identification and paragraph ranking.
    """
    return get_official_note_sections_cross_market(ticker, curr_date)


@tool
def get_earnings_call_transcript(
    ticker: Annotated[str, "ticker symbol across US or Korea markets"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
) -> str:
    """
    Retrieve the latest earnings-call transcript when available, or official management-commentary fallback.
    """
    return get_earnings_call_transcript_cross_market(ticker, curr_date)


@tool
def get_broker_reports(
    ticker: Annotated[str, "ticker symbol across US or Korea markets"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"] = None,
) -> str:
    """
    Retrieve broker / sell-side research report originals or best-effort coverage fallback.
    """
    return get_broker_reports_cross_market(ticker, curr_date)
