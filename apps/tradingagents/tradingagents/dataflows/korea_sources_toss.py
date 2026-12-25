from __future__ import annotations

from collections.abc import Callable, Mapping
from typing import Any

from mtd_shared.kr_toss_core import (
    anonymous_toss_cookie,
    extract_toss_public_api_comment_results,
    format_toss_public_api_comments,
    parse_toss_community_html,
    toss_community_unavailable_message,
)


def _anonymous_toss_cookie() -> str:
    return anonymous_toss_cookie()


def fetch_toss_stock_community(
    ticker: str,
    company_query: str | None = None,
    *,
    limit: int = 5,
    requests_module: Any,
    default_headers: dict[str, str],
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
    stock_code_from_ticker: Callable[[str], str | None],
    toss_html_matches_ticker: Callable[[str, str], bool],
    safe_date: Callable[[str], str],
    os_environ: Mapping[str, str],
    path_class: Any,
) -> str:
    del company_query

    def _fetch_toss_public_api() -> str:
        stock_code = stock_code_from_ticker(ticker)
        if not stock_code:
            return ""

        request_headers = dict(default_headers)
        request_headers.update(
            {
                "Origin": "https://www.tossinvest.com",
                "Referer": f"https://www.tossinvest.com/stocks/A{stock_code}/community",
                # 토스 공개 API 는 쿠키가 없으면 400(invalid-request)을 돌려준다
                # (2026-11-03 실측). 브라우저가 스스로 만드는 익명 쿠키 3종이면 충분하다.
                "Cookie": _anonymous_toss_cookie(),
            }
        )

        subject_id = ""
        board_topic = ""
        try:
            stock_info = requests_module.get(
                f"https://wts-info-api.tossinvest.com/api/v2/stock-infos/A{stock_code}",
                headers=request_headers,
                timeout=20,
            )
            stock_info.raise_for_status()
            result = stock_info.json().get("result", {})
            subject_id = str(result.get("guid", "")).strip()
            board_topic = normalize_text(str(result.get("name", "")).strip())
        except Exception:
            return ""

        if not subject_id:
            return ""

        results: list[dict[str, Any]] = []
        for base_url in (
            "https://wts-info-api.tossinvest.com",
            "https://wts-cert-api.tossinvest.com",
        ):
            try:
                response = requests_module.get(
                    f"{base_url}/api/v4/comments",
                    params={
                        "subjectType": "STOCK",
                        "subjectId": subject_id,
                        "commentSortType": "POPULAR",
                    },
                    headers=request_headers,
                    timeout=20,
                )
                response.raise_for_status()
                candidate_results = extract_toss_public_api_comment_results(response.json())
                if candidate_results:
                    results = candidate_results
                    break
            except Exception:
                continue

        if not results:
            return ""

        return format_toss_public_api_comments(
            ticker,
            results,
            subject_id=subject_id,
            board_topic=board_topic,
            limit=limit,
            normalize_text=normalize_text,
            safe_date=safe_date,
        )

    def _parse_toss_community_html(html_text: str, source_label: str) -> str:
        return parse_toss_community_html(
            html_text,
            ticker=ticker,
            limit=limit,
            source_label=source_label,
            normalize_text=normalize_text,
            safe_date=safe_date,
        )

    export_path = (os_environ.get("TOSSINVEST_COMMUNITY_EXPORT_PATH", "") or "").strip()
    export_dir = (os_environ.get("TOSSINVEST_COMMUNITY_EXPORT_DIR", "") or "").strip()
    html_payload = (os_environ.get("TOSSINVEST_COMMUNITY_HTML", "") or "").strip()
    export_warning = ""

    public_api_result = _fetch_toss_public_api()
    if public_api_result:
        return public_api_result

    if html_payload:
        parsed = (
            _parse_toss_community_html(html_payload, "env:TOSSINVEST_COMMUNITY_HTML")
            if toss_html_matches_ticker(html_payload, ticker)
            else ""
        )
        if parsed:
            return parsed
    stock_code = stock_code_from_ticker(ticker)
    if export_dir and stock_code:
        base_dir = path_class(export_dir)
        candidates = [
            base_dir / f"A{stock_code}.html",
            base_dir / f"{stock_code}.html",
            base_dir / f"{ticker.upper()}.html",
        ]
        for path in candidates:
            if not path.exists():
                continue
            text = path.read_text(encoding="utf-8", errors="ignore")
            if not toss_html_matches_ticker(text, ticker):
                continue
            parsed = _parse_toss_community_html(text, f"file:{path}")
            if parsed:
                return parsed
    if export_path:
        path = path_class(export_path)
        if path.exists():
            text = path.read_text(encoding="utf-8", errors="ignore")
            parsed = (
                _parse_toss_community_html(text, f"file:{path}")
                if toss_html_matches_ticker(text, ticker)
                else ""
            )
            if parsed:
                return parsed
            excerpt = normalize_text(text)[:2000]
            export_warning = (
                f"## Toss Securities community export for {ticker}\n"
                f"- Source file: {path}\n"
                f"- Warning: export file either did not match ticker {ticker} or did not contain parseable community posts, so it was not used as live data.\n"
                f"- Content excerpt: {excerpt}\n"
            )

    if stock_code:
        public_urls = (
            f"https://tossinvest.com/stocks/A{stock_code}/community",
            f"https://tossinvest.com/stocks/A{stock_code}",
            f"https://tossinvest.com/stocks/{stock_code}",
        )
        for public_url in public_urls:
            try:
                text = fetch_text(public_url)
            except Exception:
                continue
            if "/community/posts/" not in text:
                continue
            parsed = _parse_toss_community_html(text, public_url)
            if parsed:
                return parsed

    if export_warning:
        return export_warning

    return toss_community_unavailable_message()
