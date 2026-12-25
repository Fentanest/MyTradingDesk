from __future__ import annotations

from typing import Any

import requests
import urllib3
from mtd_shared.kr_web_common import (
    NAVER_MOBILE_NEWS_URL,
    extract_naver_editor_text,
    extract_naver_mobile_link,
    normalize_text,
    safe_date,
    stock_code_from_ticker,
    truncate_text,
)

urllib3.disable_warnings(urllib3.exceptions.InsecureRequestWarning)

DEFAULT_HEADERS = {
    "User-Agent": (
        "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 "
        "(KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36"
    )
}


def request_text(
    url: str,
    *,
    method: str = "GET",
    params: dict[str, Any] | None = None,
    data: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
    verify: bool = True,
    timeout: float = 12,
) -> requests.Response:
    request_headers = dict(DEFAULT_HEADERS)
    if headers:
        request_headers.update(headers)
    return requests.request(
        method,
        url,
        params=params,
        data=data,
        headers=request_headers,
        timeout=timeout,
        verify=verify,
    )


def fetch_text(
    url: str,
    *,
    method: str = "GET",
    params: dict[str, Any] | None = None,
    data: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
    verify: bool = True,
    timeout: float = 12,
) -> str:
    response = request_text(
        url,
        method=method,
        params=params,
        data=data,
        headers=headers,
        verify=verify,
        timeout=timeout,
    )
    response.raise_for_status()
    return response.text


def fetch_json(
    url: str,
    *,
    params: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
    verify: bool = True,
    timeout: float = 12,
) -> Any:
    response = request_text(
        url,
        params=params,
        headers=headers,
        verify=verify,
        timeout=timeout,
    )
    response.raise_for_status()
    return response.json()


__all__ = [
    "DEFAULT_HEADERS",
    "NAVER_MOBILE_NEWS_URL",
    "extract_naver_editor_text",
    "extract_naver_mobile_link",
    "fetch_json",
    "fetch_text",
    "normalize_text",
    "request_text",
    "safe_date",
    "stock_code_from_ticker",
    "truncate_text",
]
