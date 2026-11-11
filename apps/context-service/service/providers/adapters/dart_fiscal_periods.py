"""이미 받은 OpenDART 회사개요/보고서명으로 회계 기간을 대응한다. I/O 없음."""

from __future__ import annotations

import calendar
import re
from datetime import date

REPORT_QUARTERS = {"11013": 1, "11012": 2, "11014": 3, "11011": 4}


def fiscal_context_from_text(overview: str = "", financials: str = "") -> dict:
    month = re.search(r"^Fiscal Year End:\s*(\d{1,2})\s*$", overview, re.M)
    report = re.search(r"^- Report:\s*(.*?)\s*\((\d{4})\.(\d{2})\)", financials, re.M)
    receipts = re.findall(
        r"^- (?:Values receipt no|Receipt no):\s*(.+)$", financials, re.M
    )
    context = {
        "fiscal_end_month": int(month[1])
        if month and 1 <= int(month[1]) <= 12
        else None,
        "reports": {},
    }
    if report:
        for numbers in receipts:
            for receipt in numbers.split(","):
                context["reports"][receipt.strip()] = {
                    "year": int(report[2]),
                    "month": int(report[3]),
                    "name": report[1],
                }
    return context


def resolve_fiscal_calendar(
    context: dict | None, reports: dict[tuple[str, str], list[dict]]
) -> dict:
    """원문 bsns_year와 같은 접수번호 보고서명으로 달력 연도 차이를 확정한다."""
    context = context or {}
    month = context.get("fiscal_end_month")
    matched = []
    for (year, code), records in reports.items():
        for row in records:
            report = context.get("reports", {}).get(str(row.get("rcept_no", "")))
            if not report or str(row.get("bsns_year", year)) != year:
                continue
            quarter = REPORT_QUARTERS[code]
            if quarter != 4 and not month:
                continue  # 분기 이름만으로 1분기/3분기를 추정하지 않는다.
            # 보고서명은 그 보고 기간의 끝. 연간 끝은 남은 회계 분기만큼 뒤다.
            total = report["year"] * 12 + report["month"] - 1 + (4 - quarter) * 3
            end_year, end_month = divmod(total, 12)
            matched.append((end_month + 1, end_year - int(year)))
    unique = set(matched)
    if len(unique) != 1:
        return {
            "fiscal_end_month": month,
            "year_offset": None,
            "note": "사업연도와 실제 결산일의 대응 미확인",
        }
    report_month, offset = unique.pop()
    return {
        "fiscal_end_month": report_month,
        "year_offset": offset,
        "note": "보고서명 우선: 회사개요 결산월과 불일치"
        if month and month != report_month
        else None,
    }


def period_end(year: str, code: str, fiscal: dict) -> str:
    """확정된 회계연도 끝에서 역산. 미확정은 날짜 없는 사업연도 범주다."""
    quarter = REPORT_QUARTERS[code]
    if fiscal.get("year_offset") is None or not fiscal.get("fiscal_end_month"):
        return f"사업연도 {year}" + (f" Q{quarter}" if quarter != 4 else " Q4")
    total = (
        (int(year) + fiscal["year_offset"]) * 12
        + fiscal["fiscal_end_month"]
        - 1
        - (4 - quarter) * 3
    )
    calendar_year, month = divmod(total, 12)
    month += 1
    return date(
        calendar_year, month, calendar.monthrange(calendar_year, month)[1]
    ).isoformat()
