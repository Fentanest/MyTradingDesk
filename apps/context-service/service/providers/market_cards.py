from __future__ import annotations

import re
from typing import Any


_MARKET_URL_RE = re.compile(r"https?://[^\s)]+")
_MARKET_METRIC_RE = re.compile(r"^(?P<label>[^:]{1,80}):\s*(?P<value>.+)$")
_MARKET_LADDER_RE = re.compile(
    r"^(?P<level>L\d+):\s*bid\s+(?P<bid_price>.+?)\s+x\s+(?P<bid_volume>.+?)\s*\|\s*ask\s+(?P<ask_price>.+?)\s+x\s+(?P<ask_volume>.+)$",
    re.IGNORECASE,
)
_PLACEHOLDER_PREFIXES = (
    "<",
    "No ",
    "Error ",
)


def _is_placeholder(text: str | None) -> bool:
    value = (text or "").strip()
    if not value:
        return True
    return any(value.startswith(prefix) for prefix in _PLACEHOLDER_PREFIXES)


def _market_card_copy(market: str, card_id: str) -> dict[str, str]:
    kr_copy = {
        "official_snapshot": {
            "title": "공식 거래 스냅샷",
            "description": "KRX/LS 가격, 호가, 수급 컨텍스트를 구조화해 보여줍니다.",
        },
        "short_loan": {
            "title": "공매도 / 대차 요약",
            "description": "LS 선택종목 공매도(t1927)와 대차(t1941) 일별추이를 같은 카드에서 봅니다.",
        },
        "derivatives": {
            "title": "파생 / 호가 구조",
            "description": "선물옵션, KRX 파생, 호가 구조 보강 신호를 묶어 보여줍니다.",
        },
    }
    us_copy = {
        "official_snapshot": {
            "title": "거래 스냅샷",
            "description": "실시간 호가, 브로커 흐름, 현재가 컨텍스트를 구조화해 보여줍니다.",
        },
        "short_loan": {
            "title": "숏 / 대차 요약",
            "description": "short-interest와 대차 관련 요약을 같은 카드에서 확인합니다.",
        },
        "derivatives": {
            "title": "옵션 / 마이크로스트럭처",
            "description": "옵션 체인과 파생 프록시, open-interest 흐름을 묶어 보여줍니다.",
        },
    }
    copy_source = kr_copy if market == "kr" else us_copy
    return copy_source.get(card_id, {"title": card_id, "description": ""})


def _market_group_card_id(
    title: str,
    *,
    source_key: str,
    market: str,
) -> str:
    lowered = str(title or "").strip().lower()
    if any(
        keyword in lowered
        for keyword in (
            "short",
            "loan",
            "short-selling",
            "short interest",
            "securities-lending",
            "short-sale",
        )
    ):
        return "short_loan"
    if any(
        keyword in lowered
        for keyword in (
            "option",
            "future",
            "futures",
            "futureoption",
            "derivative",
            "open-interest",
        )
    ):
        return "derivatives"
    if any(
        keyword in lowered
        for keyword in (
            "order-book",
            "order book",
            "quote",
            "ladder",
            "broker flow",
            "institutional",
            "daily trading snapshot",
        )
    ):
        return "official_snapshot"
    if source_key == "short_loan_summary":
        return "short_loan"
    if market == "us" and source_key in {"microstructure_block", "derivatives_summary"}:
        return "derivatives"
    return "official_snapshot"


def _market_link_label(raw_label: str) -> str:
    lowered = str(raw_label or "").strip().lower()
    if lowered == "link":
        return "원문 열기"
    if lowered == "direct page":
        return "직접 페이지"
    if lowered == "krx embedded source":
        return "KRX 원문"
    return str(raw_label or "").strip() or "원문 열기"


def _market_markdown_groups(markdown: str) -> list[dict[str, Any]]:
    text = (markdown or "").strip()
    if not text or _is_placeholder(text):
        return []

    lines = text.splitlines()
    groups: list[dict[str, Any]] = []
    current_group: dict[str, Any] | None = None
    current_child: dict[str, Any] | None = None

    def ensure_group(title: str) -> dict[str, Any]:
        nonlocal current_group, current_child
        if current_group is None:
            current_group = {"title": title, "summary_lines": [], "children": []}
            groups.append(current_group)
            current_child = None
        return current_group

    for raw_line in lines:
        stripped = raw_line.strip()
        if not stripped:
            continue
        if stripped.startswith("## "):
            current_group = {
                "title": stripped[3:].strip(),
                "summary_lines": [],
                "children": [],
            }
            groups.append(current_group)
            current_child = None
            continue
        if stripped.startswith("### "):
            group = ensure_group("요약")
            current_child = {"title": stripped[4:].strip(), "lines": []}
            group["children"].append(current_child)
            continue
        group = ensure_group("요약")
        target_lines = group["summary_lines"]
        if current_child is not None:
            target_lines = current_child["lines"]
        normalized_line = stripped[2:].strip() if stripped.startswith("- ") else stripped
        if normalized_line:
            target_lines.append(normalized_line)

    return groups


def _market_ladder_row(line: str) -> dict[str, str] | None:
    match = _MARKET_LADDER_RE.match(str(line or "").strip())
    if not match:
        return None
    return {
        "level": match.group("level").upper(),
        "bid_price": match.group("bid_price").strip(),
        "bid_volume": match.group("bid_volume").strip(),
        "ask_price": match.group("ask_price").strip(),
        "ask_volume": match.group("ask_volume").strip(),
    }


def _market_urls(text: str) -> list[str]:
    return [match.group(0).rstrip(".,") for match in _MARKET_URL_RE.finditer(str(text or ""))]


def _dedupe_market_links(links: list[dict[str, str]]) -> list[dict[str, str]]:
    seen: set[tuple[str, str]] = set()
    unique: list[dict[str, str]] = []
    for link in links:
        label = str(link.get("label") or "").strip()
        href = str(link.get("href") or "").strip()
        if not href:
            continue
        key = (label, href)
        if key in seen:
            continue
        seen.add(key)
        unique.append({"label": label or "원문 열기", "href": href})
    return unique


def _build_market_summary_section(title: str, lines: list[str]) -> dict[str, Any] | None:
    metrics: list[dict[str, str]] = []
    items: list[str] = []
    notes: list[str] = []
    links: list[dict[str, str]] = []
    ladder_rows: list[dict[str, str]] = []
    source = ""

    for raw_line in lines:
        normalized = str(raw_line or "").strip()
        if not normalized:
            continue

        ladder_row = _market_ladder_row(normalized)
        if ladder_row is not None:
            ladder_rows.append(ladder_row)
            continue

        metric_match = _MARKET_METRIC_RE.match(normalized)
        if metric_match:
            label = metric_match.group("label").strip()
            value = metric_match.group("value").strip()
            urls = _market_urls(value)
            lowered_label = label.lower()
            if urls and (lowered_label == "link" or value == urls[0]):
                links.append({"label": _market_link_label(label), "href": urls[0]})
                continue
            if lowered_label == "source":
                source = value
                continue
            if lowered_label in {"note", "status"}:
                notes.append(value if lowered_label == "note" else f"Status: {value}")
                continue
            if urls and lowered_label in {"direct page", "krx embedded source"}:
                links.append({"label": _market_link_label(label), "href": urls[0]})
                continue
            metrics.append({"label": label, "value": value})
            continue

        if normalized.lower().startswith("note:"):
            notes.append(normalized.split(":", 1)[1].strip())
            continue

        urls = _market_urls(normalized)
        if urls and normalized == urls[0]:
            links.append({"label": "원문 열기", "href": urls[0]})
            continue

        items.append(normalized)

    if not metrics and not items and not notes and not links and not ladder_rows:
        return None

    section: dict[str, Any] = {
        "title": title,
        "metrics": metrics,
        "items": items,
        "notes": notes,
        "links": _dedupe_market_links(links),
        "ladder_rows": ladder_rows,
    }
    if source:
        section["source"] = source
    return section


def build_market_summary_cards(
    market: str,
    market_blocks: dict[str, Any],
) -> list[dict[str, Any]]:
    if market not in {"kr", "us"} or not isinstance(market_blocks, dict):
        return []

    candidate_keys = (
        "official_snapshot_block",
        "microstructure_block",
        "orderbook_summary",
        "institutional_flow_summary",
        "short_loan_summary",
        "derivatives_summary",
    )
    seen_blocks: set[str] = set()
    grouped_cards: dict[str, dict[str, Any]] = {}
    card_order = ["official_snapshot", "short_loan", "derivatives"]

    for source_key in candidate_keys:
        block = str(market_blocks.get(source_key) or "").strip()
        if not block or _is_placeholder(block) or block in seen_blocks:
            continue
        seen_blocks.add(block)
        for group in _market_markdown_groups(block):
            group_title = str(group.get("title") or "").strip() or "요약"
            card_id = _market_group_card_id(
                group_title,
                source_key=source_key,
                market=market,
            )
            card = grouped_cards.setdefault(
                card_id,
                {
                    "id": card_id,
                    **_market_card_copy(market, card_id),
                    "sections": [],
                    "links": [],
                },
            )
            group_sections: list[dict[str, Any]] = []
            summary_section = _build_market_summary_section(
                group_title,
                list(group.get("summary_lines") or []),
            )
            if summary_section is not None:
                group_sections.append(summary_section)
            for child in group.get("children") or []:
                child_title = str(child.get("title") or "").strip()
                child_section = _build_market_summary_section(
                    child_title,
                    list(child.get("lines") or []),
                )
                if child_section is not None:
                    group_sections.append(child_section)
            for section in group_sections:
                card["sections"].append(section)
                card["links"].extend(section.get("links") or [])

    rendered_cards: list[dict[str, Any]] = []
    for card_id in card_order:
        card = grouped_cards.get(card_id)
        if not card or not card.get("sections"):
            continue
        rendered_cards.append(
            {
                **card,
                "links": _dedupe_market_links(card.get("links") or []),
            }
        )
    return rendered_cards
