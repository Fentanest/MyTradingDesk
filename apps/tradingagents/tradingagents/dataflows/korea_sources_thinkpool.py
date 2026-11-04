from __future__ import annotations

import json
import re
from typing import Any, Callable


def _fetch_thinkpool_issue_keywords(
    stock_code: str,
    *,
    fetch_json: Callable[..., Any],
    thinkpool_issue_keyword_url: str,
) -> list[dict[str, Any]]:
    payload = fetch_json(
        thinkpool_issue_keyword_url,
        params={"code": stock_code},
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
    )
    if not isinstance(payload, list):
        return []
    return [item for item in payload if isinstance(item, dict)]


def _fetch_thinkpool_analysis_summary(
    stock_code: str,
    *,
    fetch_json: Callable[..., Any],
    thinkpool_analysis_summary_url: str,
) -> dict[str, Any]:
    payload = fetch_json(
        thinkpool_analysis_summary_url,
        params={"code": stock_code},
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
    )
    if not isinstance(payload, dict):
        return {}
    return payload


def _fetch_thinkpool_upjong(
    stock_code: str,
    *,
    fetch_json: Callable[..., Any],
    thinkpool_analysis_upjong_url: str,
) -> dict[str, Any]:
    payload = fetch_json(
        thinkpool_analysis_upjong_url,
        params={"code": stock_code},
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
    )
    if not isinstance(payload, dict):
        return {}
    return payload


def _fetch_thinkpool_modules(
    stock_code: str,
    *,
    fetch_json: Callable[..., Any],
    thinkpool_analysis_module_url: str,
) -> list[dict[str, Any]]:
    payload = fetch_json(
        thinkpool_analysis_module_url,
        params={"code": stock_code, "pno": 1},
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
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
    fetch_json: Callable[..., Any],
    normalize_text: Callable[[str], str],
    truncate_text: Callable[[str], str],
    stock_code_from_ticker: Callable[[str], str | None],
    thinkpool_issue_keyword_url: str,
    thinkpool_analysis_summary_url: str,
    thinkpool_analysis_upjong_url: str,
    thinkpool_analysis_module_url: str,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<ThinkPool snapshot unavailable: unsupported ticker format {ticker}>"

    errors: list[str] = []

    try:
        upjong = _fetch_thinkpool_upjong(
            stock_code,
            fetch_json=fetch_json,
            thinkpool_analysis_upjong_url=thinkpool_analysis_upjong_url,
        )
    except Exception as exc:
        upjong = {}
        errors.append(f"upjong:{type(exc).__name__}")

    try:
        summary = _fetch_thinkpool_analysis_summary(
            stock_code,
            fetch_json=fetch_json,
            thinkpool_analysis_summary_url=thinkpool_analysis_summary_url,
        )
    except Exception as exc:
        summary = {}
        errors.append(f"summary:{type(exc).__name__}")

    try:
        keywords = _fetch_thinkpool_issue_keywords(
            stock_code,
            fetch_json=fetch_json,
            thinkpool_issue_keyword_url=thinkpool_issue_keyword_url,
        )
    except Exception as exc:
        keywords = []
        errors.append(f"issues:{type(exc).__name__}")

    try:
        modules = _fetch_thinkpool_modules(
            stock_code,
            fetch_json=fetch_json,
            thinkpool_analysis_module_url=thinkpool_analysis_module_url,
        )
    except Exception as exc:
        modules = []
        errors.append(f"modules:{type(exc).__name__}")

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
            }
        )
        if len(rendered_modules) >= module_limit:
            break

    if not any([bold_summary, thin_summary, issue_terms, rendered_modules, upjong]):
        details = ", ".join(errors) if errors else "no parsable content"
        return f"<ThinkPool snapshot unavailable for {ticker}: {details}>"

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
            prefix = f"[{date_text}] " if date_text else ""
            lines.append(f"- {prefix}{title}")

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
            if item["summary"]:
                lines.append(f"- Summary: {item['summary']}")
            if item["detail"]:
                lines.append(f"- Detail excerpt: {item['detail']}")
            lines.append("")

    return "\n".join(lines).strip()


def _parse_thinkpool_discussion_list(
    html_text: str,
    *,
    normalize_text: Callable[[str], str],
) -> list[dict[str, str]]:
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


def _fetch_thinkpool_discussion_detail(
    stock_code: str,
    sn: str,
    *,
    fetch_text: Callable[..., str],
    truncate_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    thinkpool_discussion_detail_url: str,
) -> dict[str, str]:
    html_text = fetch_text(
        thinkpool_discussion_detail_url.format(code=stock_code, sn=sn),
        headers={"Referer": f"https://m.thinkpool.com/bbs/itemanal/list/stock_bbs.do?code={stock_code}"},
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
    # Discard non-post markup before the shared tag stripper exposes its text.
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
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
    truncate_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    stock_code_from_ticker: Callable[[str], str | None],
    thinkpool_discussion_list_url: str,
    thinkpool_discussion_detail_url: str,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<ThinkPool discussion unavailable: unsupported ticker format {ticker}>"

    try:
        html_text = fetch_text(
            thinkpool_discussion_list_url,
            params={"code": stock_code},
            headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
        )
    except Exception as exc:
        return f"<ThinkPool discussion unavailable: {type(exc).__name__}>"

    entries = _parse_thinkpool_discussion_list(html_text, normalize_text=normalize_text)
    if not entries:
        return f"<no ThinkPool discussion entries found for {ticker}>"

    lines = [f"## ThinkPool stock discussion for {ticker}", ""]
    rendered = 0
    for entry in entries:
        detail: dict[str, str] = {}
        if rendered < detail_limit:
            try:
                detail = _fetch_thinkpool_discussion_detail(
                    entry["code"],
                    entry["sn"],
                    fetch_text=fetch_text,
                    truncate_text=truncate_text,
                    safe_date=safe_date,
                    thinkpool_discussion_detail_url=thinkpool_discussion_detail_url,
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
            f"- Link: {thinkpool_discussion_detail_url.format(code=entry['code'], sn=entry['sn'])}"
        )
        if detail.get("content"):
            lines.append(f"- Content excerpt: {detail['content']}")
        lines.append("")
        rendered += 1
        if rendered >= limit:
            break

    return "\n".join(lines).strip()
