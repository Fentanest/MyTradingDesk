"""Dormant compatibility parsers for three excluded Korean communities.

DCInside, FMKorea, and Clien are deliberately absent from the production
context-service task registry and analyst bundle. Keep these parsers importable
for upstream compatibility and fixtures, but do not add a runtime caller without
the admission gates documented in
``docs/tradingagents/us-vs-kr-data-source-comparison.md`` §5.5.
"""

from __future__ import annotations

import re
from typing import Callable, Iterable
from urllib.parse import urljoin


def _parse_dc_post(
    url: str,
    *,
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
    safe_date: Callable[[str], str],
) -> dict[str, str] | None:
    try:
        text = fetch_text(url)
    except Exception:
        return None

    title_match = re.search(r'<span class="title_subject">(.*?)</span>', text, flags=re.S)
    date_match = re.search(r'<span class="gall_date" title="([^"]+)"', text)
    body_match = re.search(r'<div class="write_div"[^>]*>(.*?)</div>\s*</div>\s*</div>', text, flags=re.S)
    view_match = re.search(r'<span class="gall_count">조회\s*([0-9,]+)</span>', text)
    rec_match = re.search(r'<span class="gall_reply_num">추천\s*([0-9,]+)</span>', text)
    cmt_match = re.search(r'<span class="gall_comment"><a[^>]*>댓글\s*([0-9,]+)</a>', text)

    raw_body = body_match.group(1) if body_match else ""
    raw_body = re.sub(r"<script.*?</script>", " ", raw_body, flags=re.S | re.I)
    raw_body = re.sub(r"<style.*?</style>", " ", raw_body, flags=re.S | re.I)
    title = normalize_text(title_match.group(1) if title_match else "")
    body = normalize_text(raw_body)
    for marker in ("추천검색", "추천 비추천", "개념 추천"):
        if marker in body:
            body = body.split(marker, 1)[0].strip()
            break
    if not title and not body:
        return None
    return {
        "title": title,
        "date": safe_date(date_match.group(1) if date_match else ""),
        "body": body[:900],
        "views": view_match.group(1) if view_match else "?",
        "recs": rec_match.group(1) if rec_match else "?",
        "comments": cmt_match.group(1) if cmt_match else "?",
        "url": url,
    }


def fetch_dcinside_stock_gallery(
    query_terms: Iterable[str],
    *,
    limit: int = 4,
    scan_limit: int = 10,
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    dc_gallery_list_url: str,
) -> str:
    try:
        list_html = fetch_text(dc_gallery_list_url)
    except Exception as exc:
        return f"<DCInside stock gallery unavailable: {type(exc).__name__}>"

    links = re.findall(
        r'href="(https://gall\.dcinside\.com/board/view/\?id=neostock&no=\d+)"[^>]*>(.*?)</a>',
        list_html,
        flags=re.S,
    )
    if not links:
        return "<no DCInside stock gallery entries found>"

    keywords = [term.strip().lower() for term in query_terms if term and term.strip()]
    lines = ["## DCInside stock gallery mentions", ""]
    seen_links: set[str] = set()
    matched = 0

    for href, _ in links:
        if href in seen_links:
            continue
        seen_links.add(href)
        post = _parse_dc_post(
            href,
            fetch_text=fetch_text,
            normalize_text=normalize_text,
            safe_date=safe_date,
        )
        if not post:
            continue
        haystack = f"{post['title']} {post['body']}".lower()
        if keywords and not any(keyword in haystack for keyword in keywords):
            if len(seen_links) >= scan_limit:
                break
            continue
        lines.append(f"### {post['title'] or '(untitled post)'}")
        lines.append(f"- Date: {post['date']}")
        lines.append(f"- Views / Recs / Comments: {post['views']} / {post['recs']} / {post['comments']}")
        lines.append(f"- Link: {post['url']}")
        if post["body"]:
            lines.append(f"- Body excerpt: {post['body']}")
        lines.append("")
        matched += 1
        if matched >= limit or len(seen_links) >= scan_limit:
            break

    if matched == 0:
        return "<DCInside stock gallery had no confidently matched posts for the target ticker>"
    return "\n".join(lines).strip()


def fetch_dcinside_krstock_search(
    query_terms: Iterable[str],
    *,
    limit: int = 4,
    scan_limit: int = 8,
    fetch_text: Callable[..., str],
    matches_query_terms: Callable[[str, Iterable[str]], bool],
    normalize_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    dc_krstock_search_url: str,
) -> str:
    lines = ["## DCInside krstock fallback mentions", ""]
    seen_links: set[str] = set()
    seen_terms: set[str] = set()
    matched = 0

    for raw_term in query_terms:
        term = str(raw_term or "").strip()
        normalized_term = term.lower()
        compact_term = re.sub(r"[\s._-]+", "", normalized_term)
        if len(compact_term) < 2 or compact_term in seen_terms:
            continue
        seen_terms.add(compact_term)

        try:
            search_html = fetch_text(
                dc_krstock_search_url,
                params={
                    "id": "krstock",
                    "s_type": "search_subject_memo",
                    "s_keyword": term,
                },
            )
        except Exception:
            continue

        links = re.findall(
            r'href="(/mgallery/board/view/\?id=krstock&no=\d+[^"]*)"',
            search_html,
        )
        for href in links[:scan_limit]:
            url = urljoin("https://gall.dcinside.com", href)
            if url in seen_links:
                continue
            seen_links.add(url)

            post = _parse_dc_post(
                url,
                fetch_text=fetch_text,
                normalize_text=normalize_text,
                safe_date=safe_date,
            )
            if not post:
                continue

            haystack = f"{post['title']} {post['body']}"
            if not matches_query_terms(haystack, query_terms):
                continue

            lines.append(f"### {post['title'] or '(untitled post)'}")
            lines.append(f"- Date: {post['date']}")
            lines.append(f"- Views / Recs / Comments: {post['views']} / {post['recs']} / {post['comments']}")
            lines.append(f"- Link: {post['url']}")
            if post["body"]:
                lines.append(f"- Body excerpt: {post['body']}")
            lines.append("")
            matched += 1
            if matched >= limit:
                return "\n".join(lines).strip()

    if matched == 0:
        return "<no DCInside krstock fallback entries found>"
    return "\n".join(lines).strip()


def _parse_fmkorea_stock_post(
    url: str,
    *,
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
) -> dict[str, str] | None:
    try:
        text = fetch_text(url)
    except Exception:
        return None

    title_match = re.search(r'<span class="np_18px_span">(.*?)</span>', text, flags=re.S)
    date_match = re.search(r'<span class="date m_no">(.*?)</span>', text, flags=re.S)
    body_match = re.search(
        r'<div class="document_\d+_\d+\s+xe_content">(.*?)</div>\s*</article>',
        text,
        flags=re.S,
    )
    views_match = re.search(r"조회 수\s*<b>([^<]+)</b>", text)
    recs_match = re.search(r"추천 수\s*<b>([^<]+)</b>", text)
    comments_match = re.search(r"댓글\s*<b>([^<]+)</b>", text)

    title = normalize_text(title_match.group(1) if title_match else "")
    body = normalize_text(body_match.group(1) if body_match else "")
    if not title and not body:
        return None

    return {
        "title": title,
        "date": normalize_text(date_match.group(1) if date_match else ""),
        "body": body[:900],
        "views": normalize_text(views_match.group(1) if views_match else ""),
        "recs": normalize_text(recs_match.group(1) if recs_match else ""),
        "comments": normalize_text(comments_match.group(1) if comments_match else ""),
        "url": url,
    }


def fetch_fmkorea_stock_board(
    query_terms: Iterable[str],
    *,
    limit: int = 4,
    scan_limit: int = 12,
    fetch_text: Callable[..., str],
    fetch_fmkorea_board_html: Callable[..., tuple[str | None, str]],
    matches_query_terms: Callable[[str, Iterable[str]], bool],
    normalize_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    fetch_dcinside_krstock_search: Callable[..., str],
    fmkorea_stock_board_url: str,
) -> str:
    del safe_date
    list_html, failure_detail = fetch_fmkorea_board_html()
    if not list_html:
        dc_fallback = fetch_dcinside_krstock_search(query_terms, limit=limit)
        if dc_fallback.startswith("## "):
            return (
                f"<FMKorea stock board unavailable: {failure_detail}; "
                "using DCInside krstock fallback>\n\n"
                f"{dc_fallback}"
            )
        return (
            f"<FMKorea stock board unavailable: {failure_detail}; "
            "DCInside krstock fallback unavailable>"
        )

    row_pattern = re.compile(
        r"<tr[^>]*>\s*"
        r'<td class="cate">.*?<a [^>]*>(.*?)</a>.*?</td>\s*'
        r'<td class="title[^"]*">\s*<a href="(/[^"#?]+)"[^>]*>(.*?)</a>'
        r'(?:\s*<a[^>]*class="replyNum"[^>]*>(\d+)</a>)?.*?</td>\s*'
        r".*?<td class=\"time\">\s*(.*?)\s*</td>\s*"
        r'<td class="m_no">\s*(.*?)\s*</td>\s*'
        r'<td class="m_no m_no_voted">\s*(.*?)\s*</td>',
        flags=re.S,
    )
    entries = row_pattern.findall(list_html)
    if not entries:
        dc_fallback = fetch_dcinside_krstock_search(query_terms, limit=limit)
        if dc_fallback.startswith("## "):
            return "<no FMKorea stock-board entries found; using DCInside krstock fallback>\n\n" + dc_fallback
        return "<no FMKorea stock-board entries found>"

    lines = ["## FMKorea stock board mentions", ""]
    seen_links: set[str] = set()
    scanned = 0
    matched = 0

    for raw_category, raw_href, raw_title, raw_comment_count, raw_time, raw_views, raw_recs in entries:
        category = normalize_text(raw_category)
        if category == "공지":
            continue

        href = normalize_text(raw_href)
        if not href:
            continue
        url = urljoin(fmkorea_stock_board_url, href)
        if url in seen_links:
            continue
        seen_links.add(url)

        post = _parse_fmkorea_stock_post(
            url,
            fetch_text=fetch_text,
            normalize_text=normalize_text,
        )
        scanned += 1
        if not post:
            if scanned >= scan_limit:
                break
            continue

        haystack = " ".join(
            [
                category,
                normalize_text(raw_title),
                post.get("title", ""),
                post.get("body", ""),
            ]
        )
        if not matches_query_terms(haystack, query_terms):
            if scanned >= scan_limit:
                break
            continue

        lines.append(f"### {post['title'] or '(untitled post)'}")
        lines.append(f"- Category: {category or '?'}")
        lines.append(f"- Written at: {post['date'] or normalize_text(raw_time) or '?'}")
        lines.append(
            "- Views / Recs / Comments: "
            f"{post['views'] or normalize_text(raw_views) or '?'} / "
            f"{post['recs'] or normalize_text(raw_recs) or '?'} / "
            f"{post['comments'] or normalize_text(raw_comment_count) or '0'}"
        )
        lines.append(f"- Link: {post['url']}")
        if post["body"]:
            lines.append(f"- Body excerpt: {post['body']}")
        lines.append("")
        matched += 1
        if matched >= limit or scanned >= scan_limit:
            break

    if matched == 0:
        return "<FMKorea stock board had no confidently matched posts for the target ticker>"
    return "\n".join(lines).strip()


def _parse_clien_stock_post(
    url: str,
    *,
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
) -> dict[str, str] | None:
    try:
        text = fetch_text(url)
    except Exception:
        return None

    title_match = re.search(r'<h3 class="post_subject"[^>]*>(.*?)</h3>', text, flags=re.S)
    author_match = re.search(
        r'<span class="nickname">\s*<span title="([^"]+)">.*?</span>\s*</span>',
        text,
        flags=re.S,
    )
    views_match = re.search(
        r'<span class="view_count">\s*<span class="fa fa-eye"></span>\s*<strong>([^<]+)</strong>',
        text,
        flags=re.S,
    )
    date_match = re.search(
        r'<span class="view_count date">\s*<span class="fa fa-clock-o"></span>\s*([^<]+)',
        text,
        flags=re.S,
    )
    body_match = re.search(r'<div class="post_article"\s*>(.*?)</div>\s*</article>', text, flags=re.S)
    sympathy_match = re.search(r'<a class="symph_count[^"]*"><strong>([^<]+)</strong>명</a>', text)
    comments_match = re.search(r"댓글 • \[<strong>([^<]+)</strong>\]", text)

    title = normalize_text(title_match.group(1) if title_match else "")
    body = normalize_text(body_match.group(1) if body_match else "")
    if not title and not body:
        return None

    return {
        "title": title,
        "author": normalize_text(author_match.group(1) if author_match else ""),
        "date": normalize_text(date_match.group(1) if date_match else ""),
        "body": body[:900],
        "views": normalize_text(views_match.group(1) if views_match else ""),
        "sympathy": normalize_text(sympathy_match.group(1) if sympathy_match else ""),
        "comments": normalize_text(comments_match.group(1) if comments_match else ""),
        "url": url,
    }


def fetch_clien_stock_board(
    query_terms: Iterable[str],
    *,
    limit: int = 4,
    scan_limit: int = 12,
    fetch_text: Callable[..., str],
    matches_query_terms: Callable[[str, Iterable[str]], bool],
    normalize_text: Callable[[str], str],
    clien_stock_board_url: str,
) -> str:
    try:
        list_html = fetch_text(clien_stock_board_url)
    except Exception as exc:
        return f"<Clien stock board unavailable: {type(exc).__name__}>"

    block_pattern = re.compile(
        r'(<div class="list_item [^"]*"[^>]*data-board-sn=\d+[\s\S]*?)(?=<div class="list_item |\Z)',
        flags=re.S,
    )
    blocks = block_pattern.findall(list_html)
    if not blocks:
        return "<no Clien stock-board entries found>"

    lines = ["## Clien stock board mentions", ""]
    seen_links: set[str] = set()
    scanned = 0
    matched = 0

    for block in blocks:
        board_sn_match = re.search(r"data-board-sn=(\d+)", block)
        if not board_sn_match:
            continue

        link_match = re.search(r'<a class="list_subject" href="([^"]+)"', block)
        title_attr_match = re.search(r'<span class="subject_fixed"[^>]*title="([^"]+)"', block)
        category_match = re.search(r'<span class="shortname">\s*(.*?)\s*</span>', block, flags=re.S)
        author_match = re.search(
            r'<span class="nickname">\s*<span title="([^"]+)">.*?</span>\s*</span>',
            block,
            flags=re.S,
        )
        hit_match = re.search(r'<span class="hit">(.*?)</span>', block, flags=re.S)
        time_match = re.search(r'<div class="list_time">\s*(.*?)\s*</div>', block, flags=re.S)
        comment_count_match = re.search(r"data-comment-count=(\d+)", block)

        board_sn = board_sn_match.group(1)
        href = link_match.group(1) if link_match else f"/service/board/cm_stock/{board_sn}"
        clean_href = href.split("?", 1)[0]
        url = urljoin(clien_stock_board_url, clean_href)
        if url in seen_links:
            continue
        seen_links.add(url)

        post = _parse_clien_stock_post(
            url,
            fetch_text=fetch_text,
            normalize_text=normalize_text,
        )
        scanned += 1
        if not post:
            if scanned >= scan_limit:
                break
            continue

        list_title = normalize_text(title_attr_match.group(1) if title_attr_match else "")
        haystack = " ".join([list_title, post.get("title", ""), post.get("body", "")])
        if not matches_query_terms(haystack, query_terms):
            if scanned >= scan_limit:
                break
            continue

        lines.append(f"### {list_title or post['title'] or f'Post {board_sn}'}")
        category = normalize_text(category_match.group(1) if category_match else "")
        if category:
            lines.append(f"- Category: {category}")
        author = post["author"] or normalize_text(author_match.group(1) if author_match else "")
        if author:
            lines.append(f"- Author: {author}")
        lines.append(f"- Written at: {post['date'] or normalize_text(time_match.group(1) if time_match else '') or '?'}")
        lines.append(
            "- Views / Sympathy / Comments: "
            f"{post['views'] or normalize_text(hit_match.group(1) if hit_match else '') or '?'} / "
            f"{post['sympathy'] or '?'} / "
            f"{post['comments'] or normalize_text(comment_count_match.group(1) if comment_count_match else '') or '0'}"
        )
        lines.append(f"- Link: {post['url']}")
        if post["body"]:
            lines.append(f"- Body excerpt: {post['body']}")
        lines.append("")
        matched += 1
        if matched >= limit or scanned >= scan_limit:
            break

    if matched == 0:
        return "<Clien stock board had no confidently matched posts for the target ticker>"
    return "\n".join(lines).strip()
