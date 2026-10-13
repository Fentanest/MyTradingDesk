from __future__ import annotations

import re
from io import BytesIO
import time

import requests

from .kr_official import get_recent_periodic_report_body_dart
from .kr_web_common import fetch_text, normalize_text, stock_code_from_ticker


BROKER_REPORT_TOTAL_BUDGET_SECONDS = 3.5
BROKER_REPORT_HTML_TIMEOUT_SECONDS = 2.5
BROKER_REPORT_PDF_TIMEOUT_SECONDS = 1.5

_PDF_EXCERPT_CACHE: dict[tuple[str, int, int], str] = {}


def _extract_pdf_excerpt(
    url: str,
    *,
    pages: int = 1,
    char_limit: int = 1200,
    timeout_seconds: float = BROKER_REPORT_PDF_TIMEOUT_SECONDS,
) -> str:
    cache_key = (url, pages, char_limit)
    if cache_key in _PDF_EXCERPT_CACHE:
        return _PDF_EXCERPT_CACHE[cache_key]

    try:
        from pypdf import PdfReader
    except Exception:
        return "<PDF text extraction unavailable: pypdf not installed>"

    try:
        response = requests.get(url, timeout=max(0.5, timeout_seconds))
        response.raise_for_status()
        reader = PdfReader(BytesIO(response.content))
    except Exception as exc:
        return f"<PDF fetch unavailable: {type(exc).__name__}>"

    fragments: list[str] = []
    for page in reader.pages[:pages]:
        try:
            page_text = normalize_text(page.extract_text() or "")
        except Exception:
            continue
        if page_text:
            fragments.append(page_text)

    text = "\n".join(fragments).strip()
    if not text:
        return "<PDF text extraction returned no readable text>"
    excerpt = text[:char_limit]
    _PDF_EXCERPT_CACHE[cache_key] = excerpt
    return excerpt


def get_broker_reports(
    ticker: str,
    curr_date: str | None = None,
    *,
    limit: int = 3,
    pdf_excerpt_limit: int = 1,
) -> str:
    del curr_date
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<broker reports unavailable: unsupported ticker format {ticker}>"

    started_at = time.monotonic()

    def _remaining_budget() -> float:
        return max(0.0, BROKER_REPORT_TOTAL_BUDGET_SECONDS - (time.monotonic() - started_at))

    try:
        html_text = fetch_text(
            f"https://finance.naver.com/research/company_list.naver?searchType=itemCode&itemCode={stock_code}&page=1",
            timeout=min(BROKER_REPORT_HTML_TIMEOUT_SECONDS, max(0.5, _remaining_budget())),
        )
    except Exception as exc:
        return f"<broker reports unavailable: {type(exc).__name__}>"

    rows = re.findall(r"<tr>(.*?)</tr>", html_text, flags=re.S)
    parsed = 0
    lines = [f"## Korean broker research reports for {ticker}", ""]
    for row in rows:
        if "company_read.naver" not in row or ".pdf" not in row:
            continue
        company_match = re.search(r'class="stock_item">([^<]+)</a>', row)
        title_match = re.search(r'company_read\.naver\?[^"]+">([^<]+)</a>', row)
        broker_match = re.search(r"</a></td>\s*<td>([^<]+)</td>", row)
        pdf_match = re.search(r'href="(https://stock\.pstatic\.net/stock-research/company/[^"]+\.pdf)"', row)
        date_match = re.search(r'<td class="date" style="padding-left:5px">([^<]+)</td>', row)
        views_match = re.findall(r'<td class="date">([^<]+)</td>', row)
        if not title_match or not pdf_match:
            continue

        pdf_url = pdf_match.group(1)
        excerpt = ""
        if parsed < pdf_excerpt_limit:
            remaining_budget = _remaining_budget()
            if remaining_budget > 0:
                excerpt = _extract_pdf_excerpt(
                    pdf_url,
                    timeout_seconds=min(BROKER_REPORT_PDF_TIMEOUT_SECONDS, remaining_budget),
                )
        lines.append(f"### {normalize_text(title_match.group(1))}")
        if company_match:
            lines.append(f"- Company: {normalize_text(company_match.group(1))}")
        if broker_match:
            lines.append(f"- Broker: {normalize_text(broker_match.group(1))}")
        if date_match:
            lines.append(f"- Date: {normalize_text(date_match.group(1))}")
        if views_match:
            lines.append(f"- Views: {normalize_text(views_match[-1])}")
        lines.append(f"- PDF: {pdf_url}")
        if excerpt:
            lines.append(f"- Original-text excerpt: {excerpt}")
        lines.append("")
        parsed += 1
        if parsed >= limit:
            break

    if parsed == 0:
        return f"<broker reports unavailable: no parseable Naver research rows found for {ticker}>"
    return "\n".join(lines).strip()


def get_earnings_call_transcript(ticker: str, curr_date: str | None = None) -> str:
    return get_earnings_call_transcript_with_options(ticker, curr_date)


def get_earnings_call_transcript_with_options(
    ticker: str,
    curr_date: str | None = None,
    *,
    include_fallback_body: bool = True,
    fallback_max_headings: int = 6,
    fallback_max_paragraphs: int = 10,
) -> str:
    lines = [
        f"## Earnings call / management commentary for {ticker}",
        "",
        "- Status: a standardized public Korea earnings-call transcript feed is not configured in this project.",
    ]
    if not include_fallback_body:
        lines.extend(
            [
                "- Fallback: omitted in the full bundle to keep refresh latency lower.",
                "- Detail: open the dedicated reports or official panel to fetch the richer OpenDART narrative on demand.",
            ]
        )
        return "\n".join(lines).strip()

    lines.extend(
        [
            "- Fallback: official filing narrative from OpenDART periodic reports is provided below.",
            "",
        ]
    )
    body = get_recent_periodic_report_body_dart(
        ticker,
        curr_date,
        max_headings=fallback_max_headings,
        max_paragraphs=fallback_max_paragraphs,
    )
    return "\n".join(lines).strip() + "\n\n" + body
