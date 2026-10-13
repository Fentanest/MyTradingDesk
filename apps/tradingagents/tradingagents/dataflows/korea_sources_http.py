from __future__ import annotations

from collections.abc import Mapping
import time
from typing import Any, Callable

import requests
import urllib3


urllib3.disable_warnings(urllib3.exceptions.InsecureRequestWarning)


def request_text(
    url: str,
    *,
    method: str = "GET",
    params: dict[str, Any] | None = None,
    data: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
    verify: bool = True,
    default_headers: Mapping[str, str],
) -> requests.Response:
    request_headers = dict(default_headers)
    if headers:
        request_headers.update(headers)
    return requests.request(
        method,
        url,
        params=params,
        data=data,
        headers=request_headers,
        timeout=20,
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
    request_text_fn: Callable[..., requests.Response],
) -> str:
    response = request_text_fn(
        url,
        method=method,
        params=params,
        data=data,
        headers=headers,
        verify=verify,
    )
    response.raise_for_status()
    return response.text


def fetch_json(
    url: str,
    *,
    params: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
    verify: bool = True,
    request_text_fn: Callable[..., requests.Response],
) -> Any:
    response = request_text_fn(
        url,
        params=params,
        headers=headers,
        verify=verify,
    )
    response.raise_for_status()
    return response.json()


def read_optional_env_key(
    env_key: str,
    *,
    environ: Mapping[str, str],
) -> str | None:
    key = environ.get(env_key, "").strip()
    return key or None


def fetch_fmkorea_board_html(
    *,
    request_text_fn: Callable[..., requests.Response],
    board_url: str,
    headers_fn: Callable[[], dict[str, str]],
    is_security_page_fn: Callable[[str], bool],
    format_request_exception_fn: Callable[[Exception], str],
    format_failure_fn: Callable[[requests.Response], str],
    sleep_fn: Callable[[float], None] = time.sleep,
    max_attempts: int = 3,
) -> tuple[str | None, str]:
    last_detail = "unknown error"

    for attempt in range(1, max_attempts + 1):
        try:
            response = request_text_fn(
                board_url,
                headers=headers_fn(),
            )
        except (requests.ConnectionError, requests.Timeout) as exc:
            last_detail = format_request_exception_fn(exc)
            if attempt < max_attempts:
                sleep_fn(0.4 * attempt)
                continue
            return None, last_detail
        except requests.RequestException as exc:
            return None, format_request_exception_fn(exc)

        text = response.text
        if response.status_code >= 400 or is_security_page_fn(text):
            last_detail = format_failure_fn(response)
            if response.status_code >= 500 and attempt < max_attempts:
                sleep_fn(0.4 * attempt)
                continue
            return None, last_detail

        return text, f"HTTP {response.status_code}"

    return None, last_detail
