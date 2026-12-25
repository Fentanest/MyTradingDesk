import json
from typing import Annotated

from langchain_core.tools import tool
from langgraph.prebuilt import InjectedState

from tradingagents.agents.utils._tool_helpers import run_date_window_vendor_tool
from tradingagents.dataflows.advanced_market_data import (
    get_institutional_broker_flow as get_institutional_broker_flow_cross_market,
)
from tradingagents.dataflows.advanced_market_data import (
    get_options_chain_analysis as get_options_chain_analysis_cross_market,
)
from tradingagents.dataflows.advanced_market_data import (
    get_realtime_quote_orderbook as get_realtime_quote_orderbook_cross_market,
)
from tradingagents.dataflows.advanced_market_data import (
    get_short_interest_data as get_short_interest_data_cross_market,
)
from tradingagents.dataflows.interface import route_to_vendor
from tradingagents.dataflows.krx_openapi import (
    get_krx_service_data,
    get_market_snapshot_krx,
    list_supported_krx_services,
)


@tool
def get_stock_data(
    symbol: Annotated[str, "ticker symbol of the company"],
    start_date: Annotated[str, "Start date in yyyy-mm-dd format"],
    end_date: Annotated[str, "End date in yyyy-mm-dd format"],
    trade_date: Annotated[str, InjectedState("trade_date")] = "",
) -> str:
    """
    Retrieve stock price data (OHLCV) for a given ticker symbol.
    Uses the configured core_stock_apis vendor.
    Args:
        symbol (str): Ticker symbol of the company, e.g. AAPL, TSM
        start_date (str): Start date in yyyy-mm-dd format
        end_date (str): End date in yyyy-mm-dd format
    Returns:
        str: A formatted dataframe containing the stock price data for the specified ticker symbol in the specified date range.
    """
    return run_date_window_vendor_tool(
        "get_stock_data",
        symbol,
        start_date,
        end_date,
        trade_date,
        route_to_vendor_fn=route_to_vendor,
    )


@tool
def get_official_exchange_snapshot(
    ticker: Annotated[str, "ticker symbol, especially useful for Korea-listed stocks such as 005930.KS"],
    curr_date: Annotated[str, "current date you are trading at, yyyy-mm-dd"],
) -> str:
    """
    Retrieve the official KRX daily trading snapshot for a Korea-listed equity.
    Useful for market context such as official close, turnover, and market cap.
    """
    return get_market_snapshot_krx(ticker, curr_date)


@tool
def list_official_krx_services(
    group: Annotated[
        str,
        "optional KRX service group such as indices, stocks, etp, bonds, derivatives, general, or esg. Leave blank to list all supported services.",
    ] = "",
) -> str:
    """
    List the KRX OpenAPI services wired into this project.
    The registry is intentionally conservative so the agent can discover exact API IDs
    without repeatedly probing the KRX portal.
    """
    return list_supported_krx_services(group or None)


@tool
def get_official_krx_service_data(
    service: Annotated[
        str,
        "KRX API ID such as stk_bydd_trd or the exact Korean service name such as 유가증권 일별매매정보.",
    ],
    request_params_json: Annotated[
        str,
        "JSON object of request parameters, for example {\"basDd\":\"20260519\"}. Keep calls sparse because excessive KRX traffic risks blocking.",
    ] = "{}",
) -> str:
    """
    Retrieve data from a registered KRX OpenAPI service using either its API ID
    or exact Korean service name. Calls are throttled and cached to avoid
    overloading KRX.
    """
    try:
        params = json.loads(request_params_json or "{}")
        if not isinstance(params, dict):
            raise ValueError("request_params_json must decode to a JSON object.")
    except Exception as exc:
        return f"## KRX Service Result\nStatus: unavailable\nDetails: Failed to parse request_params_json: {exc}\n"
    return get_krx_service_data(service, params)


@tool
def get_options_chain_analysis(
    ticker: Annotated[str, "Ticker symbol of the company or asset"],
    curr_date: Annotated[str, "Current date in yyyy-mm-dd format"] = None,
) -> str:
    """
    Retrieve options-chain structure, open-interest concentration, and put/call balance.
    """
    return get_options_chain_analysis_cross_market(ticker, curr_date)


@tool
def get_realtime_quote_orderbook(
    ticker: Annotated[str, "Ticker symbol of the company or asset"],
    curr_date: Annotated[str, "Current date in yyyy-mm-dd format"] = None,
) -> str:
    """
    Retrieve a real-time quote and top-of-book order snapshot.
    """
    return get_realtime_quote_orderbook_cross_market(ticker, curr_date)


@tool
def get_institutional_broker_flow(
    ticker: Annotated[str, "Ticker symbol of the company or asset"],
    curr_date: Annotated[str, "Current date in yyyy-mm-dd format"] = None,
) -> str:
    """
    Retrieve institutional positioning and broker-action / broker-ranking context.
    """
    return get_institutional_broker_flow_cross_market(ticker, curr_date)


@tool
def get_short_interest_data(
    ticker: Annotated[str, "Ticker symbol of the company or asset"],
    curr_date: Annotated[str, "Current date in yyyy-mm-dd format"] = None,
) -> str:
    """
    Retrieve short-interest / short-selling context for the ticker.
    """
    return get_short_interest_data_cross_market(ticker, curr_date)
