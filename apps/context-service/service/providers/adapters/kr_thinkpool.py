from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor
import json
import re
import time
from typing import Any

from .kr_web_common import fetch_json, fetch_text, normalize_text, safe_date, stock_code_from_ticker, truncate_text


THINKPOOL_ANALYSIS_SUMMARY_URL = "https://api.thinkpool.com/item/analysis/summary"
THINKPOOL_ANALYSIS_UPJONG_URL = "https://api.thinkpool.com/item/analysis/upjong"
THINKPOOL_ISSUE_KEYWORD_URL = "https://api.thinkpool.com/item/issue/keywordList"
THINKPOOL_ANALYSIS_MODULE_URL = "https://api.thinkpool.com/item/analysis/module"
THINKPOOL_DISCUSSION_LIST_URL = "https://m.thinkpool.com/bbs/itemanal/list/stock_bbs.do"
THINKPOOL_DISCUSSION_DETAIL_URL = "https://m.thinkpool.com/stockDiscuss/{code}/cont/{sn}"
THINKPOOL_DISCUSSION_DETAIL_TOTAL_BUDGET_SECONDS = 4.0
THINKPOOL_ITEM_URL = "https://www.thinkpool.com/item/{code}"


def _fetch_thinkpool_issue_keywords(stock_code: str) -> list[dict[str, Any]]:
    payload = fetch_json(
        THINKPOOL_ISSUE_KEYWORD_URL,
        params={"code": stock_code},
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
        timeout=6,
    )
    if not isinstance(payload, list):
        return []
    return [item for item in payload if isinstance(item, dict)]


def _fetch_thinkpool_analysis_summary(stock_code: str) -> dict[str, Any]:
    payload = fetch_json(
        THINKPOOL_ANALYSIS_SUMMARY_URL,
        params={"code": stock_code},
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
        timeout=6,
    )
    if not isinstance(payload, dict):
        return {}
    return payload


def _fetch_thinkpool_upjong(stock_code: str) -> dict[str, Any]:
    payload = fetch_json(
        THINKPOOL_ANALYSIS_UPJONG_URL,
        params={"code": stock_code},
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
        timeout=6,
    )
    if not isinstance(payload, dict):
        return {}
    return payload


def _fetch_thinkpool_modules(stock_code: str) -> list[dict[str, Any]]:
    payload = fetch_json(
        THINKPOOL_ANALYSIS_MODULE_URL,
        params={"code": stock_code, "pno": 1},
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
        timeout=6,
    )
    if not isinstance(payload, list):
        return []
    return [item for item in payload if isinstance(item, dict)]


def fetch_thinkpool_issue_news_report_snapshot(
    ticker: str,
    *,
    headline_limit: int = 5,
    module_limit: int = 3,
    keyword_limit: int = 8,
    include_modules: bool = True,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<ThinkPool snapshot unavailable: unsupported ticker format {ticker}>"

    errors: list[str] = []
    upjong: dict[str, Any] = {}
    summary: dict[str, Any] = {}
    keywords: list[dict[str, Any]] = []
    modules: list[dict[str, Any]] = []

    fetchers = {
        "upjong": _fetch_thinkpool_upjong,
        "summary": _fetch_thinkpool_analysis_summary,
        "issues": _fetch_thinkpool_issue_keywords,
    }
    if include_modules and module_limit > 0:
        fetchers["modules"] = _fetch_thinkpool_modules
    results: dict[str, Any] = {}
    with ThreadPoolExecutor(max_workers=len(fetchers)) as executor:
        future_map = {
            name: executor.submit(fetcher, stock_code)
            for name, fetcher in fetchers.items()
        }
        for name, future in future_map.items():
            try:
                results[name] = future.result()
            except Exception as exc:
                errors.append(f"{name}:{type(exc).__name__}")

    upjong = results.get("upjong") if isinstance(results.get("upjong"), dict) else {}
    summary = results.get("summary") if isinstance(results.get("summary"), dict) else {}
    keywords = results.get("issues") if isinstance(results.get("issues"), list) else []
    modules = results.get("modules") if isinstance(results.get("modules"), list) else []

    bold_summary = normalize_text(str((summary.get("boldSummary") or {}).get("text") or ""))
    thin_summary = [
        item for item in (summary.get("thinSummaryList") or [])
        if isinstance(item, dict) and normalize_text(str(item.get("title") or ""))
    ]
    issue_terms = [
        normalize_text(str(item.get("is_str") or ""))
        for item in keywords
        if normalize_text(str(item.get("is_str") or ""))
    ]
    issue_terms = list(dict.fromkeys(issue_terms))

    rendered_modules: list[dict[str, str]] = []
    for item in modules:
        title = normalize_text(str(item.get("module_title") or item.get("module_name") or ""))
        summary_text = normalize_text(str(item.get("module_summary") or ""))
        detail = truncate_text(str(item.get("module_cnts") or ""), 900)
        if not title and not summary_text and not detail:
            continue
        rendered_modules.append(
            {
                "name": normalize_text(str(item.get("module_name") or "")),
                "title": title,
                "date": normalize_text(str(item.get("module_date") or "")),
                "summary": summary_text,
                "detail": detail,
                "link": normalize_text(str(item.get("module_url") or "")),
            }
        )
        if len(rendered_modules) >= module_limit:
            break

    if not any([bold_summary, thin_summary, issue_terms, rendered_modules, upjong]):
        details = ", ".join(errors) if errors else "no parsable content"
        return f"<ThinkPool snapshot unavailable for {ticker}: {details}>"

    item_url = THINKPOOL_ITEM_URL.format(code=stock_code)
    lines = [f"## ThinkPool issue / news / report snapshot for {ticker}", ""]

    market_type = normalize_text(str(upjong.get("type") or ""))
    category_name = normalize_text(str(upjong.get("ctName") or ""))
    framing = normalize_text(str(upjong.get("header") or ""))
    if market_type or category_name:
        lines.append(f"- Market context: {' / '.join(part for part in [market_type, category_name] if part)}")
    if framing:
        lines.append(f"- Framing: {framing}")
    if issue_terms:
        lines.append(f"- Key issues: {', '.join(issue_terms[:keyword_limit])}")
    if bold_summary:
        lines.append(f"- ThinkPool summary: {bold_summary}")
    lines.append(f"- Link: {item_url}")
    if errors:
        lines.append(f"- Partial fetch warnings: {', '.join(errors)}")

    if thin_summary:
        lines.append("")
        lines.append("### Recent ThinkPool headlines")
        for item in thin_summary[:headline_limit]:
            title = normalize_text(str(item.get("title") or ""))
            if not title:
                continue
            date_text = normalize_text(str(item.get("wDate") or ""))
            headline_link = normalize_text(
                str(
                    item.get("url")
                    or item.get("link")
                    or item.get("href")
                    or item.get("item_url")
                    or item_url
                )
            )
            prefix = f"[{date_text}] " if date_text else ""
            lines.append(f"### {prefix}{title}")
            lines.append(f"- Link: {headline_link}")

    if rendered_modules:
        lines.append("")
        lines.append("### ThinkPool analysis modules")
        for item in rendered_modules:
            title = item["title"] or item["name"] or "ThinkPool module"
            lines.append(f"### {title}")
            if item["name"] and item["name"] != title:
                lines.append(f"- Module: {item['name']}")
            if item["date"]:
                lines.append(f"- Published: {item['date']}")
            if item["link"]:
                lines.append(f"- Link: {item['link']}")
            if item["summary"]:
                lines.append(f"- Summary: {item['summary']}")
            if item["detail"]:
                lines.append(f"- Detail excerpt: {item['detail']}")
            lines.append("")

    return "\n".join(lines).strip()


def _parse_thinkpool_discussion_list(html_text: str) -> list[dict[str, str]]:
    blocks = re.findall(r'(?is)<div class="post">(.*?)</div>\s*</div>', html_text)
    entries: list[dict[str, str]] = []
    for block in blocks:
        link_match = re.search(r'/stockDiscuss/([0-9]{6})/cont/([0-9]+)', block)
        title_match = re.search(r'(?is)<span class="obj">(.*?)</span>', block)
        nick_match = re.search(r'(?is)<span class="nickname[^"]*">(.*?)</span>', block)
        date_match = re.search(r'(?is)<span class="date[^"]*">(.*?)</span>', block)
        views_match = re.search(r'조회\s*<em>([^<]+)</em>', block)
        votes_match = re.search(r'추/반\s*<em>([^<]+)/([^<]+)</em>', block)
        comments_match = re.search(r'(?is)<span class="recount">\[(\d+)\]</span>', block)
        if not link_match or not title_match:
            continue
        entries.append(
            {
                "code": link_match.group(1),
                "sn": link_match.group(2),
                "title": normalize_text(title_match.group(1)),
                "writer": normalize_text(nick_match.group(1) if nick_match else ""),
                "date": normalize_text(date_match.group(1) if date_match else ""),
                "views": normalize_text(views_match.group(1) if views_match else ""),
                "recommends": normalize_text(votes_match.group(1) if votes_match else ""),
                "opposes": normalize_text(votes_match.group(2) if votes_match else ""),
                "comments": normalize_text(comments_match.group(1) if comments_match else ""),
            }
        )
    return entries


def _fetch_thinkpool_discussion_detail(stock_code: str, sn: str, *, timeout: float = 4) -> dict[str, str]:
    html_text = fetch_text(
        THINKPOOL_DISCUSSION_DETAIL_URL.format(code=stock_code, sn=sn),
        headers={"Referer": f"https://m.thinkpool.com/bbs/itemanal/list/stock_bbs.do?code={stock_code}"},
        timeout=timeout,
    )
    content_match = re.search(
        r'(?is)<div class="viewContent">\s*<div>(.*?)</div>\s*<div class="board-top-btn">',
        html_text,
    )
    regdate_match = re.search(r'regdate:"([^"]+)"', html_text)
    regdate_raw = regdate_match.group(1) if regdate_match else ""
    if regdate_raw:
        try:
            regdate_raw = json.loads(f'"{regdate_raw}"')
        except Exception:
            pass
    content = content_match.group(1) if content_match else ""
    # Strip embedded CSS/scripts before tags are removed and text is truncated.
    content = re.sub(r"<(style|script)\b[^>]*>.*?</\1\s*>", " ", content, flags=re.I | re.S)
    return {
        "content": truncate_text(content, 1200),
        "regdate": safe_date(regdate_raw),
    }


def fetch_thinkpool_stock_discussion(
    ticker: str,
    *,
    limit: int = 6,
    detail_limit: int = 4,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<ThinkPool discussion unavailable: unsupported ticker format {ticker}>"

    try:
        html_text = fetch_text(
            THINKPOOL_DISCUSSION_LIST_URL,
            params={"code": stock_code},
            headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
            timeout=6,
        )
    except Exception as exc:
        return f"<ThinkPool discussion unavailable: {type(exc).__name__}>"

    entries = _parse_thinkpool_discussion_list(html_text)
    if not entries:
        return f"<no ThinkPool discussion entries found for {ticker}>"

    lines = [f"## ThinkPool stock discussion for {ticker}", ""]
    rendered = 0
    started_at = time.monotonic()
    for entry in entries:
        detail: dict[str, str] = {}
        remaining_budget = THINKPOOL_DISCUSSION_DETAIL_TOTAL_BUDGET_SECONDS - (time.monotonic() - started_at)
        if rendered < detail_limit and remaining_budget > 0:
            try:
                detail = _fetch_thinkpool_discussion_detail(
                    entry["code"],
                    entry["sn"],
                    timeout=min(4.0, max(0.5, remaining_budget)),
                )
            except Exception:
                detail = {}

        title = entry["title"] or f"Post {entry['sn']}"
        lines.append(f"### {title}")
        if entry["writer"]:
            lines.append(f"- Writer: {entry['writer']}")
        written_at = detail.get("regdate") or entry["date"]
        if written_at:
            lines.append(f"- Written at: {written_at}")
        lines.append(
            "- Views / Recs / Opposes / Comments: "
            f"{entry['views'] or '?'} / {entry['recommends'] or '?'} / {entry['opposes'] or '?'} / {entry['comments'] or '0'}"
        )
        lines.append(
            f"- Link: {THINKPOOL_DISCUSSION_DETAIL_URL.format(code=entry['code'], sn=entry['sn'])}"
        )
        if detail.get("content"):
            lines.append(f"- Content excerpt: {detail['content']}")
        lines.append("")
        rendered += 1
        if rendered >= limit:
            break

    return "\n".join(lines).strip()
