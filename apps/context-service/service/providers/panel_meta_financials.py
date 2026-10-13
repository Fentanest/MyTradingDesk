from __future__ import annotations

import csv
from io import StringIO
import re
from typing import Any


def extract_statement_metrics(sections: list[dict[str, Any]]) -> list[dict[str, str]]:
    metrics: list[dict[str, str]] = []
    section_statement_titles = {
        "income statement",
        "balance sheet",
        "cash flow statement",
    }

    for section in sections:
        section_title = str(section.get("title") or "").strip()
        section_is_statement = section_title.lower() in section_statement_titles
        for item in section.get("items", []) or []:
            line = str(item or "").strip()
            match = re.match(r"^(?P<statement>[^:]+):\s*(?P<label>[^=]+?)\s*=\s*(?P<value>.+)$", line)
            if match:
                metrics.append(
                    {
                        "statement": match.group("statement").strip(),
                        "label": match.group("label").strip(),
                        "value": match.group("value").strip(),
                    }
                )
                continue
            if not section_is_statement:
                continue
            section_match = re.match(r"^(?P<label>[^=]+?)\s*=\s*(?P<value>.+)$", line)
            if section_match:
                metrics.append(
                    {
                        "statement": section_title,
                        "label": section_match.group("label").strip(),
                        "value": section_match.group("value").strip(),
                    }
                )

    return metrics


def _extract_statement_metrics_from_csv(markdown: str) -> list[dict[str, str]]:
    metrics: list[dict[str, str]] = []
    statement_block_pattern = re.compile(
        r"(?ms)^#\s+(?P<heading>(?:Income Statement|Balance Sheet|Cash Flow)[^\n]*)\n(?P<body>.*?)(?=^#\s+(?:Income Statement|Balance Sheet|Cash Flow)|\Z)"
    )

    for match in statement_block_pattern.finditer(markdown or ""):
        heading = match.group("heading").strip()
        body = match.group("body")
        lines = [line.rstrip() for line in body.splitlines() if line.strip()]
        csv_start = next((idx for idx, line in enumerate(lines) if "," in line), -1)
        if csv_start < 0:
            continue
        try:
            rows = list(csv.reader(StringIO("\n".join(lines[csv_start:]))))
        except Exception:
            continue
        if len(rows) < 2:
            continue
        data_columns = rows[0][1:]
        for row in rows[1:]:
            if len(row) < 2:
                continue
            label = row[0].strip()
            if not label:
                continue
            value = next((cell.strip() for cell in row[1:] if cell.strip()), "")
            period = data_columns[0].strip() if data_columns else ""
            rendered_value = value if not period else f"{value} ({period})"
            if rendered_value:
                metrics.append(
                    {
                        "statement": heading.split(" for ", 1)[0].strip(),
                        "label": label,
                        "value": rendered_value,
                    }
                )

    return metrics


# yfinance 고정 계정명 목록 — 주식수(주)·주당 지표는 금액이 아니므로 "백만USD"
# 스케일 대상이 아니다. 휴리스틱 매칭이 아니라 정확 일치만 태깅한다(오탐 방지).
_NON_MONETARY_VALUE_FORMATS: dict[str, str] = {
    "Ordinary Shares Number": "shares",
    "Share Issued": "shares",
    "Treasury Shares Number": "shares",
    "Preferred Shares Number": "shares",
    "Basic Average Shares": "shares",
    "Diluted Average Shares": "shares",
    "Basic EPS": "per_share",
    "Diluted EPS": "per_share",
}


def _extract_statement_groups_from_csv(markdown: str) -> list[dict[str, Any]]:
    groups: list[dict[str, Any]] = []
    statement_block_pattern = re.compile(
        r"(?ms)^#\s+(?P<heading>(?:Income Statement|Balance Sheet|Cash Flow)[^\n]*)\n(?P<body>.*?)(?=^#\s+(?:Income Statement|Balance Sheet|Cash Flow)|\Z)"
    )

    for match in statement_block_pattern.finditer(markdown or ""):
        heading = match.group("heading").strip()
        body = match.group("body")
        lines = [line.rstrip() for line in body.splitlines() if line.strip()]
        csv_start = next((idx for idx, line in enumerate(lines) if "," in line), -1)
        if csv_start < 0:
            continue
        try:
            rows = list(csv.reader(StringIO("\n".join(lines[csv_start:]))))
        except Exception:
            continue
        if len(rows) < 2:
            continue
        data_columns = [cell.strip() for cell in rows[0][1:]]
        current_period = data_columns[0] if data_columns else ""
        previous_period = data_columns[1] if len(data_columns) > 1 else ""
        metrics: list[dict[str, Any]] = []
        for row in rows[1:]:
            if len(row) < 2:
                continue
            label = row[0].strip()
            if not label:
                continue
            current_value = row[1].strip() if len(row) > 1 and row[1].strip() else "-"
            previous_value = row[2].strip() if len(row) > 2 and row[2].strip() else "-"
            rendered_value = (
                f"{current_value} ({current_period})" if current_period else current_value
            )
            metrics.append(
                {
                    "label": label,
                    "value": rendered_value,
                    "current_value": current_value,
                    "previous_value": previous_value,
                    "detail": "-",
                    "value_format": _NON_MONETARY_VALUE_FORMATS.get(label, "number"),
                }
            )
        if metrics:
            groups.append(
                {
                    "statement": heading.split(" for ", 1)[0].strip(),
                    "metrics": metrics,
                }
            )
    return groups


def _extract_statement_period_labels(
    markdown: str,
    sections: list[dict[str, Any]],
) -> tuple[str, str]:
    csv_groups = _extract_statement_groups_from_csv(markdown)
    if csv_groups:
        first_value = str(csv_groups[0]["metrics"][0]["value"] or "")
        current_match = re.search(r"\(([^)]+)\)$", first_value)
        current_period = current_match.group(1).strip() if current_match else ""
        previous_period = ""
        first_previous = str(csv_groups[0]["metrics"][0].get("previous_value") or "").strip()
        if first_previous and first_previous != "-":
            header_rows = [
                line.rstrip()
                for line in (markdown or "").splitlines()
                if line.strip()
            ]
            csv_header = next((line for line in header_rows if line.startswith(",") and "," in line[1:]), "")
            if csv_header:
                columns = [cell.strip() for cell in next(csv.reader([csv_header]))[1:]]
                if len(columns) > 1:
                    previous_period = columns[1]
        return current_period, previous_period

    current_period = ""
    previous_period = ""
    for section in sections:
        for item in section.get("items", []) or []:
            line = str(item or "").strip()
            if "period end:" in line.lower() and not current_period:
                current_period = line.split("period end:", 1)[1].split(",", 1)[0].strip(" )")
            if "prev:" in line.lower() and "@" in line and not previous_period:
                previous_period = line.rsplit("@", 1)[1].strip(" )")
            if current_period and previous_period:
                return current_period, previous_period
    return current_period, previous_period


def extract_statement_format(markdown: str, sections: list[dict[str, Any]]) -> dict[str, str]:
    items = [
        str(item or "").strip()
        for section in sections
        for item in (section.get("items") or [])
        if str(item or "").strip()
    ]
    normalized_markdown = (markdown or "").lower()
    current_period_label, previous_period_label = _extract_statement_period_labels(
        markdown, sections
    )

    unit_label = ""
    currency = ""
    scale = ""
    if "opendart detailed financial statements" in normalized_markdown or any(
        " krw " in f" {item.lower()} " for item in items
    ):
        unit_label = "백만원"
        currency = "KRW"
        scale = "million"
        current_period_label = current_period_label or "당기"
        previous_period_label = previous_period_label or "전기"
    elif (
        "official sec xbrl detailed financial statements" in normalized_markdown
        or "fallback market-vendor financial statements" in normalized_markdown
        or re.search(r"(?m)^#\s+(Income Statement|Balance Sheet|Cash Flow)", markdown or "")
    ):
        unit_label = "백만USD"
        currency = "USD"
        scale = "million"
        current_period_label = current_period_label or "당기"
        previous_period_label = previous_period_label or "전기"

    return {
        "unit_label": unit_label,
        "currency": currency,
        "scale": scale,
        "current_period_label": current_period_label,
        "previous_period_label": previous_period_label,
    }


def extract_statement_groups(markdown: str, sections: list[dict[str, Any]]) -> list[dict[str, Any]]:
    metrics = extract_statement_metrics(sections)
    if not metrics:
        return _extract_statement_groups_from_csv(markdown)
    if not metrics:
        return []

    groups: dict[str, list[dict[str, str]]] = {}
    for metric in metrics:
        statement = str(metric.get("statement") or "").strip() or "Statement"
        groups.setdefault(statement, []).append(
            {
                "label": str(metric.get("label") or "").strip(),
                "value": str(metric.get("value") or "").strip(),
            }
        )

    return [
        {"statement": statement, "metrics": values}
        for statement, values in groups.items()
        if values
    ]
