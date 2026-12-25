from typing import Annotated

from langchain_core.tools import tool
from langgraph.prebuilt import InjectedState

from tradingagents.agents.utils._tool_helpers import run_date_window_vendor_tool
from tradingagents.dataflows.date_window import as_of
from tradingagents.dataflows.interface import route_to_vendor
from tradingagents.dataflows.korea_sources import (
    fetch_korean_policy_feeds,
    fetch_naver_finance_company_news,
)
from tradingagents.dataflows.opendart import (
    get_normalized_insider_activity_dart,
    get_recent_disclosures_dart,
)


@tool
def get_news(
    ticker: Annotated[str, "Ticker symbol"],
    start_date: Annotated[str, "Start date in yyyy-mm-dd format"],
    end_date: Annotated[str, "End date in yyyy-mm-dd format"],
    trade_date: Annotated[str, InjectedState("trade_date")] = "",
) -> str:
    """
    Retrieve news data for a given ticker symbol.
    Uses the configured news_data vendor.
    Args:
        ticker (str): Ticker symbol
        start_date (str): Start date in yyyy-mm-dd format
        end_date (str): End date in yyyy-mm-dd format
    Returns:
        str: A formatted string containing news data
    """
    return run_date_window_vendor_tool(
        "get_news",
        ticker,
        start_date,
        end_date,
        trade_date,
        route_to_vendor_fn=route_to_vendor,
    )

@tool
def get_global_news(
    curr_date: Annotated[str, "Current date in yyyy-mm-dd format"],
    look_back_days: Annotated[int | None, "Days to look back; omit to use the configured default"] = None,
    limit: Annotated[int | None, "Max articles to return; omit to use the configured default"] = None,
    trade_date: Annotated[str, InjectedState("trade_date")] = "",
) -> str:
    """
    Retrieve global news data.
    Uses the configured news_data vendor. Defaults for look_back_days and
    limit come from DEFAULT_CONFIG (global_news_lookback_days,
    global_news_article_limit); pass explicit values to override.

    Args:
        curr_date (str): Current date in yyyy-mm-dd format
        look_back_days (int): Number of days to look back; omit to inherit config
        limit (int): Maximum number of articles to return; omit to inherit config

    Returns:
        str: A formatted string containing global news data
    """
    return route_to_vendor("get_global_news", as_of(curr_date, trade_date), look_back_days, limit)

@tool
def get_insider_transactions(
    ticker: Annotated[str, "ticker symbol"],
    trade_date: Annotated[str, InjectedState("trade_date")] = "",
) -> str:
    """
    Retrieve insider transaction information about a company.
    Uses the configured news_data vendor.
    Args:
        ticker (str): Ticker symbol of the company
    Returns:
        str: A report of insider transaction data
    """
    return route_to_vendor("get_insider_transactions", ticker, trade_date or None)


@tool
def get_official_disclosures(
    ticker: Annotated[str, "Ticker symbol, especially useful for Korea-listed stocks such as 005930.KS"],
    start_date: Annotated[str, "Start date in yyyy-mm-dd format"],
    end_date: Annotated[str, "End date in yyyy-mm-dd format"],
) -> str:
    """
    Retrieve official corporate disclosure filings from OpenDART.
    Particularly useful for Korea-listed equities when OPENDART_API_KEY is configured.
    """
    return get_recent_disclosures_dart(ticker, start_date, end_date)


@tool
def get_korean_domestic_media(
    ticker: Annotated[str, "Korea-listed ticker such as 005930.KS"],
    start_date: Annotated[str, "Start date in yyyy-mm-dd format"],
    end_date: Annotated[str, "End date in yyyy-mm-dd format"],
) -> str:
    """
    Retrieve Korea-focused domestic media coverage for a listed company.
    Uses the Naver Finance news stream plus Naver mobile article parsing.
    """
    return fetch_naver_finance_company_news(ticker, start_date, end_date)


@tool
def get_korean_policy_feed(
    curr_date: Annotated[str, "Current date in yyyy-mm-dd format"],
) -> str:
    """
    Retrieve official Korean policy and ministry feeds from BOK, MOFE, and MOTIE.
    """
    return fetch_korean_policy_feeds(curr_date)


@tool
def get_korean_insider_activity(
    ticker: Annotated[str, "Korea-listed ticker such as 005930.KS"],
    curr_date: Annotated[str, "Current date in yyyy-mm-dd format"] = None,
) -> str:
    """
    Retrieve normalized Korean insider and major-shareholder activity from OpenDART.
    """
    return get_normalized_insider_activity_dart(ticker, curr_date)
