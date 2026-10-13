from __future__ import annotations

import os
from pathlib import Path
import time
from typing import Any, Iterable

import requests

from . import korea_sources_endpoints as _korea_sources_endpoints
from . import korea_sources_http as _korea_sources_http
from . import korea_sources_naver as _korea_sources_naver
from . import korea_sources_policy as _korea_sources_policy
from . import korea_sources_thinkpool as _korea_sources_thinkpool
from . import korea_sources_community as _korea_sources_community
from . import korea_sources_toss as _korea_sources_toss
from . import korea_sources_shared as _korea_sources_shared


_DEFAULT_HEADERS = _korea_sources_endpoints.DEFAULT_HEADERS
_NAVER_DISCUSSION_API_URL = _korea_sources_endpoints.NAVER_DISCUSSION_API_URL
_NAVER_BOARD_URL = _korea_sources_endpoints.NAVER_BOARD_URL
_NAVER_BOARD_READ_URL = _korea_sources_endpoints.NAVER_BOARD_READ_URL
_NAVER_BOARD_DETAIL_URL = _korea_sources_endpoints.NAVER_BOARD_DETAIL_URL
_NAVER_DISCUSSION_DETAIL_URL = _korea_sources_endpoints.NAVER_DISCUSSION_DETAIL_URL
_NAVER_FINANCE_NEWS_IFRAME_URL = _korea_sources_endpoints.NAVER_FINANCE_NEWS_IFRAME_URL
_NAVER_MOBILE_NEWS_URL = _korea_sources_endpoints.NAVER_MOBILE_NEWS_URL
_THINKPOOL_ANALYSIS_SUMMARY_URL = _korea_sources_endpoints.THINKPOOL_ANALYSIS_SUMMARY_URL
_THINKPOOL_ANALYSIS_UPJONG_URL = _korea_sources_endpoints.THINKPOOL_ANALYSIS_UPJONG_URL
_THINKPOOL_ISSUE_KEYWORD_URL = _korea_sources_endpoints.THINKPOOL_ISSUE_KEYWORD_URL
_THINKPOOL_ANALYSIS_MODULE_URL = _korea_sources_endpoints.THINKPOOL_ANALYSIS_MODULE_URL
_THINKPOOL_DISCUSSION_LIST_URL = _korea_sources_endpoints.THINKPOOL_DISCUSSION_LIST_URL
_THINKPOOL_DISCUSSION_DETAIL_URL = _korea_sources_endpoints.THINKPOOL_DISCUSSION_DETAIL_URL
_DC_GALLERY_LIST_URL = _korea_sources_endpoints.DC_GALLERY_LIST_URL
_DC_KRSTOCK_SEARCH_URL = _korea_sources_endpoints.DC_KRSTOCK_SEARCH_URL
_FMKOREA_STOCK_BOARD_URL = _korea_sources_endpoints.FMKOREA_STOCK_BOARD_URL
_CLIEN_STOCK_BOARD_URL = _korea_sources_endpoints.CLIEN_STOCK_BOARD_URL
_MOFE_PRESS_RSS_URLS = _korea_sources_endpoints.MOFE_PRESS_RSS_URLS
_MOTIE_PRESS_RSS_URLS = _korea_sources_endpoints.MOTIE_PRESS_RSS_URLS
_BOK_POLICY_PAGE_URL = _korea_sources_endpoints.BOK_POLICY_PAGE_URL
_BOK_ECOS_BASE_URL = _korea_sources_endpoints.BOK_ECOS_BASE_URL
_BOK_ECOS_API_KEY_ENV = _korea_sources_endpoints.BOK_ECOS_API_KEY_ENV


def _request_text(
    url: str,
    *,
    method: str = "GET",
    params: dict[str, Any] | None = None,
    data: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
    verify: bool = True,
) -> requests.Response:
    return _korea_sources_http.request_text(
        url,
        method=method,
        params=params,
        data=data,
        headers=headers,
        verify=verify,
        default_headers=_DEFAULT_HEADERS,
    )


def _fetch_text(
    url: str,
    *,
    method: str = "GET",
    params: dict[str, Any] | None = None,
    data: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
    verify: bool = True,
) -> str:
    return _korea_sources_http.fetch_text(
        url,
        method=method,
        params=params,
        data=data,
        headers=headers,
        verify=verify,
        request_text_fn=_request_text,
    )


def _fetch_json(
    url: str,
    *,
    params: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
    verify: bool = True,
) -> Any:
    return _korea_sources_http.fetch_json(
        url,
        params=params,
        headers=headers,
        verify=verify,
        request_text_fn=_request_text,
    )


_fmkorea_headers = _korea_sources_shared.fmkorea_headers
_is_fmkorea_security_page = _korea_sources_shared.is_fmkorea_security_page
_format_request_exception = _korea_sources_shared.format_request_exception
_format_fmkorea_failure = _korea_sources_shared.format_fmkorea_failure


def _fetch_fmkorea_board_html(*, max_attempts: int = 3) -> tuple[str | None, str]:
    return _korea_sources_http.fetch_fmkorea_board_html(
        request_text_fn=_request_text,
        board_url=_FMKOREA_STOCK_BOARD_URL,
        headers_fn=_fmkorea_headers,
        is_security_page_fn=_is_fmkorea_security_page,
        format_request_exception_fn=_format_request_exception,
        format_failure_fn=_format_fmkorea_failure,
        sleep_fn=time.sleep,
        max_attempts=max_attempts,
    )


_normalize_text = _korea_sources_shared.normalize_text
_truncate_text = _korea_sources_shared.truncate_text
_stock_code_from_ticker = _korea_sources_shared.stock_code_from_ticker
_matches_query_terms = _korea_sources_shared.matches_query_terms
_toss_html_matches_ticker = _korea_sources_shared.toss_html_matches_ticker


def _bok_ecos_api_key() -> str | None:
    return _korea_sources_http.read_optional_env_key(
        _BOK_ECOS_API_KEY_ENV,
        environ=os.environ,
    )


_safe_date = _korea_sources_shared.safe_date


def fetch_naver_finance_company_news(
    ticker: str,
    start_date: str | None = None,
    end_date: str | None = None,
    *,
    limit: int = 8,
) -> str:
    return _korea_sources_naver.fetch_naver_finance_company_news(
        ticker,
        start_date,
        end_date,
        limit=limit,
        fetch_text=_fetch_text,
        normalize_text=_normalize_text,
        stock_code_from_ticker=_stock_code_from_ticker,
        naver_finance_news_iframe_url=_NAVER_FINANCE_NEWS_IFRAME_URL,
        naver_mobile_news_url=_NAVER_MOBILE_NEWS_URL,
    )


def fetch_naver_stock_discussion(ticker: str, *, limit: int = 8) -> str:
    return _korea_sources_naver.fetch_naver_stock_discussion(
        ticker,
        limit=limit,
        request_text=_request_text,
        fetch_text=_fetch_text,
        stock_code_from_ticker=_stock_code_from_ticker,
        normalize_text=_normalize_text,
        safe_date=_safe_date,
        naver_discussion_api_url=_NAVER_DISCUSSION_API_URL,
        naver_board_url=_NAVER_BOARD_URL,
        naver_board_read_url=_NAVER_BOARD_READ_URL,
        naver_board_detail_url=_NAVER_BOARD_DETAIL_URL,
        naver_discussion_detail_url=_NAVER_DISCUSSION_DETAIL_URL,
    )
def fetch_thinkpool_stock_discussion(
    ticker: str,
    *,
    limit: int = 6,
    detail_limit: int = 4,
) -> str:
    return _korea_sources_thinkpool.fetch_thinkpool_stock_discussion(
        ticker,
        limit=limit,
        detail_limit=detail_limit,
        fetch_text=_fetch_text,
        normalize_text=_normalize_text,
        truncate_text=_truncate_text,
        safe_date=_safe_date,
        stock_code_from_ticker=_stock_code_from_ticker,
        thinkpool_discussion_list_url=_THINKPOOL_DISCUSSION_LIST_URL,
        thinkpool_discussion_detail_url=_THINKPOOL_DISCUSSION_DETAIL_URL,
    )


def fetch_thinkpool_issue_news_report_snapshot(
    ticker: str,
    *,
    headline_limit: int = 5,
    module_limit: int = 3,
    keyword_limit: int = 8,
) -> str:
    return _korea_sources_thinkpool.fetch_thinkpool_issue_news_report_snapshot(
        ticker,
        headline_limit=headline_limit,
        module_limit=module_limit,
        keyword_limit=keyword_limit,
        fetch_json=_fetch_json,
        normalize_text=_normalize_text,
        truncate_text=_truncate_text,
        stock_code_from_ticker=_stock_code_from_ticker,
        thinkpool_issue_keyword_url=_THINKPOOL_ISSUE_KEYWORD_URL,
        thinkpool_analysis_summary_url=_THINKPOOL_ANALYSIS_SUMMARY_URL,
        thinkpool_analysis_upjong_url=_THINKPOOL_ANALYSIS_UPJONG_URL,
        thinkpool_analysis_module_url=_THINKPOOL_ANALYSIS_MODULE_URL,
    )


def fetch_dcinside_stock_gallery(
    query_terms: Iterable[str],
    *,
    limit: int = 4,
    scan_limit: int = 10,
) -> str:
    return _korea_sources_community.fetch_dcinside_stock_gallery(
        query_terms,
        limit=limit,
        scan_limit=scan_limit,
        fetch_text=_fetch_text,
        normalize_text=_normalize_text,
        safe_date=_safe_date,
        dc_gallery_list_url=_DC_GALLERY_LIST_URL,
    )


def fetch_dcinside_krstock_search(
    query_terms: Iterable[str],
    *,
    limit: int = 4,
    scan_limit: int = 8,
) -> str:
    return _korea_sources_community.fetch_dcinside_krstock_search(
        query_terms,
        limit=limit,
        scan_limit=scan_limit,
        fetch_text=_fetch_text,
        matches_query_terms=_matches_query_terms,
        normalize_text=_normalize_text,
        safe_date=_safe_date,
        dc_krstock_search_url=_DC_KRSTOCK_SEARCH_URL,
    )


def fetch_fmkorea_stock_board(
    query_terms: Iterable[str],
    *,
    limit: int = 4,
    scan_limit: int = 12,
) -> str:
    return _korea_sources_community.fetch_fmkorea_stock_board(
        query_terms,
        limit=limit,
        scan_limit=scan_limit,
        fetch_text=_fetch_text,
        fetch_fmkorea_board_html=_fetch_fmkorea_board_html,
        matches_query_terms=_matches_query_terms,
        normalize_text=_normalize_text,
        safe_date=_safe_date,
        fetch_dcinside_krstock_search=fetch_dcinside_krstock_search,
        fmkorea_stock_board_url=_FMKOREA_STOCK_BOARD_URL,
    )


def fetch_clien_stock_board(
    query_terms: Iterable[str],
    *,
    limit: int = 4,
    scan_limit: int = 12,
) -> str:
    return _korea_sources_community.fetch_clien_stock_board(
        query_terms,
        limit=limit,
        scan_limit=scan_limit,
        fetch_text=_fetch_text,
        matches_query_terms=_matches_query_terms,
        normalize_text=_normalize_text,
        clien_stock_board_url=_CLIEN_STOCK_BOARD_URL,
    )


def fetch_toss_stock_community(
    ticker: str,
    company_query: str | None = None,
    *,
    limit: int = 5,
) -> str:
    return _korea_sources_toss.fetch_toss_stock_community(
        ticker,
        company_query,
        limit=limit,
        requests_module=requests,
        default_headers=_DEFAULT_HEADERS,
        fetch_text=_fetch_text,
        normalize_text=_normalize_text,
        stock_code_from_ticker=_stock_code_from_ticker,
        toss_html_matches_ticker=_toss_html_matches_ticker,
        safe_date=_safe_date,
        os_environ=os.environ,
        path_class=Path,
    )


def fetch_mofe_press_releases(*, limit: int = 5) -> str:
    return _korea_sources_policy.fetch_mofe_press_releases(
        limit=limit,
        fetch_text=_fetch_text,
        mofe_press_rss_urls=_MOFE_PRESS_RSS_URLS,
    )


def fetch_motie_press_releases(*, limit: int = 5) -> str:
    return _korea_sources_policy.fetch_motie_press_releases(
        limit=limit,
        fetch_text=_fetch_text,
        motie_press_rss_urls=_MOTIE_PRESS_RSS_URLS,
    )


def fetch_bok_monetary_policy_updates(*, limit: int = 5) -> str:
    return _korea_sources_policy.fetch_bok_monetary_policy_updates(
        limit=limit,
        fetch_text=_fetch_text,
        normalize_text=_normalize_text,
        bok_policy_page_url=_BOK_POLICY_PAGE_URL,
    )


def fetch_bok_ecos_key_statistics(*, limit: int = 12) -> str:
    return _korea_sources_policy.fetch_bok_ecos_key_statistics(
        limit=limit,
        requests_module=requests,
        default_headers=_DEFAULT_HEADERS,
        bok_ecos_base_url=_BOK_ECOS_BASE_URL,
        bok_ecos_api_key_env=_BOK_ECOS_API_KEY_ENV,
        bok_ecos_api_key=_bok_ecos_api_key,
    )


def fetch_korean_policy_feeds(curr_date: str | None = None, *, limit_per_source: int = 4) -> str:
    return _korea_sources_policy.fetch_korean_policy_feeds(
        curr_date,
        limit_per_source=limit_per_source,
        fetch_bok_monetary_policy_updates=fetch_bok_monetary_policy_updates,
        fetch_bok_ecos_key_statistics=fetch_bok_ecos_key_statistics,
        fetch_mofe_press_releases=fetch_mofe_press_releases,
        fetch_motie_press_releases=fetch_motie_press_releases,
    )
