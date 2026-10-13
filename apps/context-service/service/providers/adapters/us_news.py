from __future__ import annotations

from .us_finnhub import get_finnhub_company_news, get_finnhub_global_news

DEFAULT_COMPANY_NEWS_LIMIT = 20
DEFAULT_GLOBAL_NEWS_LIMIT = 10
DEFAULT_GLOBAL_NEWS_QUERIES = [
    "Federal Reserve interest rates inflation",
    "S&P 500 earnings GDP economic outlook",
    "geopolitical risk trade war sanctions",
    "ECB Bank of England BOJ central bank policy",
    "oil commodities supply chain energy",
]


def get_company_news(ticker: str, start_date: str, end_date: str, limit: int = DEFAULT_COMPANY_NEWS_LIMIT) -> str:
    return get_finnhub_company_news(ticker, start_date, end_date, limit=limit)


def get_news_yfinance(ticker: str, start_date: str, end_date: str, limit: int = DEFAULT_COMPANY_NEWS_LIMIT) -> str:
    """Deprecated import-compatible name; live source is Finnhub."""
    return get_finnhub_company_news(ticker, start_date, end_date, limit=limit)


def get_global_news_yfinance(
    curr_date: str,
    look_back_days: int = 7,
    limit: int = DEFAULT_GLOBAL_NEWS_LIMIT,
    queries: list[str] | None = None,
) -> str:
    del queries
    return get_finnhub_global_news(curr_date, look_back_days=look_back_days, limit=limit)
