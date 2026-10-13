from __future__ import annotations

from tradingagents.dataflows import korea_sources


def test_fetch_fmkorea_board_html_wrapper_forwards_max_attempts(monkeypatch):
    seen: dict[str, object] = {}

    def fake_fetch_fmkorea_board_html(
        *,
        request_text_fn,
        board_url,
        headers_fn,
        is_security_page_fn,
        format_request_exception_fn,
        format_failure_fn,
        sleep_fn,
        max_attempts: int = 3,
    ) -> tuple[str | None, str]:
        seen["request_text_fn"] = request_text_fn
        seen["max_attempts"] = max_attempts
        seen["board_url"] = board_url
        return "legacy-board-html", f"HTTP {max_attempts}"

    monkeypatch.setattr(korea_sources._korea_sources_http, "fetch_fmkorea_board_html", fake_fetch_fmkorea_board_html)

    html, detail = korea_sources._fetch_fmkorea_board_html(max_attempts=7)

    assert html == "legacy-board-html"
    assert detail == "HTTP 7"
    assert seen["max_attempts"] == 7
    assert seen["board_url"] == korea_sources._FMKOREA_STOCK_BOARD_URL
    assert seen["request_text_fn"] is korea_sources._request_text
