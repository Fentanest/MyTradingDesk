from __future__ import annotations

import time

from tradingagents.dataflows import korea_sources


def test_fetch_fmkorea_board_html_wrapper_delegates_adapter_dependencies(monkeypatch):
    seen: dict[str, object] = {}

    def fake_fetch_fmkorea_board_html(
        *,
        request_text_fn,
        board_url: str,
        headers_fn,
        is_security_page_fn,
        format_request_exception_fn,
        format_failure_fn,
        sleep_fn,
        max_attempts: int = 3,
    ) -> tuple[str | None, str]:
        seen["request_text_fn"] = request_text_fn
        seen["board_url"] = board_url
        seen["headers_fn"] = headers_fn
        seen["is_security_page_fn"] = is_security_page_fn
        seen["format_request_exception_fn"] = format_request_exception_fn
        seen["format_failure_fn"] = format_failure_fn
        seen["sleep_fn"] = sleep_fn
        seen["max_attempts"] = max_attempts
        return "legacy-board-html", "HTTP 200"

    monkeypatch.setattr(korea_sources._korea_sources_http, "fetch_fmkorea_board_html", fake_fetch_fmkorea_board_html)

    html, detail = korea_sources._fetch_fmkorea_board_html()

    assert html == "legacy-board-html"
    assert detail == "HTTP 200"
    assert seen["board_url"] == korea_sources._FMKOREA_STOCK_BOARD_URL
    assert seen["request_text_fn"] is korea_sources._request_text
    assert seen["headers_fn"] is korea_sources._fmkorea_headers
    assert seen["is_security_page_fn"] is korea_sources._is_fmkorea_security_page
    assert seen["format_request_exception_fn"] is korea_sources._format_request_exception
    assert seen["format_failure_fn"] is korea_sources._format_fmkorea_failure
    assert seen["sleep_fn"] is time.sleep
    assert seen["max_attempts"] == 3
