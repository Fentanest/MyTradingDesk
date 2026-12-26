from __future__ import annotations

import io
import zipfile
from datetime import datetime

import pytest
from mtd_shared.disclosure_notes import extract_opendart_note_sections
from mtd_shared.opendart_core import (
    base_report_name,
    classify_opendart_note_blocks,
    clean_xml_fragment,
    collect_report_body_blocks,
    extract_document_xml_from_zip,
    extract_xml_document_blocks,
    extract_xml_regex_blocks,
    format_company_overview,
    format_financial_statement_details,
    format_normalized_insider_activity,
    format_periodic_report_body,
    format_prioritized_note_sections,
    format_recent_disclosures,
    latest_rows_until,
    latest_statement_correction,
    parse_corp_codes_zip,
    periodic_lookup_window,
    periodic_report_key,
    periodic_report_sort_key,
    prioritized_note_scored_rows,
    report_business_year,
    report_code_from_name,
    select_relevant_paragraphs,
    statement_receipt,
    statement_rows,
)


def _zip_with_xml(xml_bytes: bytes, name: str = "CORPCODE.xml") -> bytes:
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as zf:
        zf.writestr(name, xml_bytes)
    return buffer.getvalue()


def test_parse_corp_codes_zip_and_extract_document_xml() -> None:
    xml = (
        "<result>"
        "<list><corp_code>00126380</corp_code><corp_name>삼성전자</corp_name>"
        "<stock_code>005930</stock_code><modify_date>20260101</modify_date></list>"
        "<list><corp_code>00000001</corp_code><corp_name>비상장</corp_name>"
        "<stock_code> </stock_code><modify_date>20260101</modify_date></list>"
        "</result>"
    ).encode()
    assert parse_corp_codes_zip(_zip_with_xml(xml)) == {
        "005930": {
            "corp_code": "00126380",
            "corp_name": "삼성전자",
            "stock_code": "005930",
            "modify_date": "20260101",
        }
    }

    document_xml = _zip_with_xml("<DOCUMENT>텍스트</DOCUMENT>".encode(), "doc.xml")
    assert extract_document_xml_from_zip(document_xml) == "<DOCUMENT>텍스트</DOCUMENT>"
    with_bad_byte = _zip_with_xml(b"<DOCUMENT>ok\xff</DOCUMENT>", "doc.xml")
    assert extract_document_xml_from_zip(with_bad_byte) == "<DOCUMENT>ok</DOCUMENT>"


def test_clean_xml_fragment() -> None:
    assert clean_xml_fragment("<b> hello </b>\n <i> world </i>") == "hello world"


def test_extract_xml_document_blocks_and_regex_fallback() -> None:
    paragraph = "P" * 40
    xml = (
        "<DOCUMENT>"
        "<TITLE>주석 1. 회계정책</TITLE>"
        f"<P>{paragraph}</P>"
        "<TD>too short</TD>"
        "</DOCUMENT>"
    )
    blocks = extract_xml_document_blocks(xml)
    assert blocks == (("heading", "주석 1. 회계정책"), ("paragraph", paragraph))

    assert extract_xml_document_blocks(
        xml,
        max_heading_length=5,
        min_paragraph_length=50,
    ) == ()

    regex_blocks = extract_xml_regex_blocks(
        f"<TITLE>제목</TITLE><P>{paragraph}</P>",
        dedupe=False,
    )
    assert regex_blocks == (("heading", "제목"), ("paragraph", paragraph))

    malformed = f"<DOCUMENT><TITLE>제목</TITLE><P>{paragraph}</P>"
    assert extract_xml_document_blocks(malformed) == regex_blocks

    promoted = extract_xml_document_blocks(
        f"<DOCUMENT><DIV>주석 1. 회계정책</DIV><P>{paragraph}</P></DOCUMENT>",
        heading_predicate=lambda text: text == "주석 1. 회계정책",
    )
    assert promoted == (("heading", "주석 1. 회계정책"), ("paragraph", paragraph))


def test_classify_opendart_note_blocks() -> None:
    blocks = [
        ("heading", "일반 제목"),
        ("paragraph", "주석 1. 회계정책"),
        ("paragraph", "too short"),
        ("paragraph", "P" * 40),
    ]
    assert classify_opendart_note_blocks(blocks) == (
        ("heading", "일반 제목"),
        ("heading", "주석 1. 회계정책"),
        ("paragraph", "P" * 40),
    )


def test_collect_report_body_blocks_and_select_relevant_paragraphs() -> None:
    blocks = [
        ("heading", "short"),
        ("heading", "x" * 121),
        ("heading", "short"),
        ("paragraph", "p" * 500),
        ("paragraph", "q" * 501),
        ("paragraph", "p" * 500),
    ]
    headings, paragraphs = collect_report_body_blocks(blocks)
    assert headings == ["short"]
    assert paragraphs == ["p" * 500]

    assert select_relevant_paragraphs(["plain", "has 매출", "also 매출"], ["매출"], 1) == ["has 매출"]
    assert select_relevant_paragraphs(["plain", "other"], ["매출"], 1) == ["plain"]


def test_periodic_lookup_window_variants() -> None:
    assert periodic_lookup_window("2026-10-20") == ("2025-10-20", "2026-10-20")
    assert periodic_lookup_window("2024-02-29") == (
        "2023-02-28",
        "2024-02-29",
    )
    with pytest.raises(ValueError):
        periodic_lookup_window("2024-02-29", clamp_leap_day=False)
    assert periodic_lookup_window(now=datetime(2024, 3, 1)) == (
        "2023-03-01",
        "2024-03-01",
    )


def test_report_name_helpers_period_key_and_correction() -> None:
    assert base_report_name("[기재정정][첨부정정]사업보고서 (2023.12)") == "사업보고서 (2023.12)"
    assert report_code_from_name("분기보고서 (2024.09)") == "11014"
    assert report_code_from_name("분기보고서 (2024.03)") == "11013"
    assert report_code_from_name("[기재정정]사업보고서 (2025.12)", 12) == "11011"
    assert report_code_from_name("분기보고서 (2025.06)", 3) == "11013"
    assert report_code_from_name("분기보고서 (2025.12)", 3) == "11014"
    assert report_code_from_name("other") is None

    assert report_business_year(
        {"report_nm": "사업보고서 (2026.03)", "rcept_dt": "20260501"},
        fiscal_end_month=3,
    ) == "2025"
    assert report_business_year(
        {"report_nm": "사업보고서 (2026.03)", "rcept_dt": "20260501"},
        fiscal_end_month=3,
        preserve_period_text=True,
    ) == "2025"
    assert report_business_year(
        {"report_nm": "분기보고서 (2025.06)", "rcept_dt": "20250814"},
        fiscal_end_month=3,
    ) == "2025"
    assert report_business_year(
        {"report_nm": "005930", "rcept_dt": "20260310"},
        preserve_period_text=True,
    ) == "2026"
    assert report_business_year(
        {"report_nm": "사업보고서 (2025.12)", "rcept_dt": "20260310"},
        preserve_period_text=True,
    ) == "2025"

    q3 = {"report_nm": "분기보고서 (2023.09)", "rcept_dt": "20231114", "rcept_no": "1"}
    corrected = {
        "report_nm": "[기재정정]사업보고서 (2023.12)",
        "rcept_dt": "20240329",
        "rcept_no": "2",
    }
    attachment = {
        "report_nm": "[첨부정정]사업보고서 (2023.12)",
        "rcept_dt": "20240330",
        "rcept_no": "3",
    }
    assert periodic_report_key(q3) == ("분기보고서", "202309")
    assert periodic_report_sort_key(corrected) == ("202312", "20240329", "2")
    assert latest_statement_correction([q3, corrected, attachment]) == "2"
    assert latest_statement_correction([q3]) is None


def test_statement_rows_receipt_and_latest_rows() -> None:
    assert statement_rows({"status": "013"}) == []
    with pytest.raises(LookupError):
        statement_rows({"list": []}, error_cls=LookupError)
    rows = [{"rcept_no": "A"}]
    assert statement_rows({"list": rows}) is rows
    assert statement_receipt(rows) == "A"
    assert statement_receipt([{"rcept_no": "A"}, {"rcept_no": "B"}]) is None
    assert statement_receipt([{"rcept_no": ""}]) is None
    assert statement_receipt(["not-a-row"]) is None

    exec_rows = [
        {"rcept_dt": "2024-10-22", "name": "a"},
        {"rcept_dt": "2026-01-05", "name": "b"},
        {"rcept_dt": "2025-03-01", "name": "c"},
    ]
    kept = latest_rows_until(exec_rows, "2025-06-15", 2)
    assert [row["name"] for row in kept] == ["c", "a"]
    assert kept[0] is exec_rows[2]
    major_rows = [
        {"rcept_dt": "20241025", "name": "x"},
        {"rcept_dt": "20251201", "name": "y"},
    ]
    assert [row["name"] for row in latest_rows_until(major_rows, "2025-06-15", 5)] == ["x"]
    assert [row["name"] for row in latest_rows_until(major_rows, None, 5)] == ["y", "x"]


def test_company_overview_and_recent_disclosures_formatting() -> None:
    overview = format_company_overview(
        "005930.KS",
        {
            "corp_name": "삼성전자",
            "stock_code": "005930",
            "ceo_nm": "",
            "induty_code": "264",
        },
        retrieved_at="2026-05-22 08:15:00",
    )
    assert overview.splitlines() == [
        "# Official OpenDART Company Overview for 005930.KS",
        "# Data retrieved on: 2026-05-22 08:15:00",
        "",
        "Corporation Name: 삼성전자",
        "Stock Code: 005930",
        "Industry Code: 264",
    ]

    rendered = format_recent_disclosures(
        "005930.KS",
        "2026-10-13",
        "2026-10-20",
        [
            {
                "corp_name": "삼성전자",
                "report_nm": "분기보고서",
                "rcept_dt": "20261016",
                "flr_nm": "삼성전자",
                "rcept_no": "123",
                "rm": "유연",
            },
            {"report_nm": "", "rcept_no": ""},
        ],
        limit=2,
    )
    assert "### 분기보고서 (company: 삼성전자, date: 20261016, filer: 삼성전자)" in rendered
    assert "Note: 유연" in rendered
    assert "Link: https://dart.fss.or.kr/dsaf001/main.do?rcpNo=123" in rendered
    assert "### No title (company: 005930.KS, date: ?, filer: ?)" in rendered


def test_financial_statement_details_formatting() -> None:
    report = {"report_nm": "분기보고서 (2026.03)", "rcept_dt": "20260516", "rcept_no": "selected"}
    rows = [
        {"sj_nm": "재무상태표", "account_nm": "자산총계", "thstrm_amount": "100", "frmtrm_amount": "90", "account_detail": "-", "rcept_no": "values"},
        {"sj_nm": "재무상태표", "account_nm": "기타", "thstrm_amount": "1", "frmtrm_amount": "0"},
        {"sj_nm": "손익계산서", "account_nm": "매출액", "thstrm_amount": "50", "frmtrm_amount": "40"},
    ]
    rendered = format_financial_statement_details(
        "005930.KS",
        report,
        rows,
        max_accounts=2,
        values_receipt_no="values",
        corrected=True,
    )
    assert "- Values receipt no: values" in rendered
    assert "- 정정 공시 반영" in rendered
    assert "- 재무상태표: 자산총계 = 100 KRW (prev: 90, detail: -)" in rendered
    assert "#### 재무상태표" in rendered
    assert "#### 손익계산서" not in rendered

    plain = format_financial_statement_details("005930.KS", report, rows)
    assert "Values receipt no" not in plain
    assert "정정 공시 반영" not in plain
    assert "#### 손익계산서" in plain


def test_periodic_report_body_formatting() -> None:
    report = {"report_nm": "사업보고서 (2025.12)", "rcept_dt": "20260310", "rcept_no": "9"}
    rendered = format_periodic_report_body(
        "005930.KS",
        report,
        ["h1", "h2"],
        ["p1"],
        max_headings=1,
        include_link=True,
    )
    assert "- Link: https://dart.fss.or.kr/dsaf001/main.do?rcpNo=9" in rendered
    assert "- h1" in rendered and "- h2" not in rendered
    assert "### Body excerpts\n- p1" in rendered
    no_link = format_periodic_report_body(
        "005930.KS",
        report,
        ["h1"],
        ["p1"],
        include_link=False,
    )
    assert "Link:" not in no_link


def test_normalized_insider_activity_formatting_variants() -> None:
    executive = [
        {
            "rcept_dt": "2025-06-10",
            "repror": "홍길동",
            "isu_exctv_ofcps": "상무",
            "isu_exctv_rgist_at": "비등기임원",
            "sp_stock_lmp_cnt": "10",
            "sp_stock_lmp_irds_cnt": "",
            "sp_stock_lmp_rate": "0.01",
        }
    ]
    major = [
        {
            "rcept_dt": "20250601",
            "repror": "법인",
            "stkqy": "100",
            "stkrt": "5.1",
            "stkqy_irds": "5",
            "stkrt_irds": "0.2",
            "report_resn": "",
        }
    ]
    context_like = format_normalized_insider_activity(
        "005930.KS",
        executive,
        major,
        failed_lines=["- Fetch failed: major-holder disclosures (ReadTimeout)"],
        blank_before_failed=True,
    )
    assert context_like.splitlines()[:4] == [
        "## Normalized Korean insider/shareholding activity for 005930.KS",
        "",
        "- Fetch failed: major-holder disclosures (ReadTimeout)",
        "",
    ]
    assert "delta 0, stake 0.01%" in context_like
    assert "Reason: -" in context_like

    source_like = format_normalized_insider_activity(
        "005930.KS",
        executive,
        major,
        max_items=1,
        delta_default="unknown",
        failed_lines=["<OpenDART unavailable>"],
        blank_before_failed=False,
    )
    assert source_like.splitlines()[:3] == [
        "## Normalized Korean insider/shareholding activity for 005930.KS",
        "<OpenDART unavailable>",
        "",
    ]
    assert "delta unknown" in source_like


def test_prioritized_note_sections_formatting() -> None:
    report = {"report_nm": "사업보고서 (2025.12)", "rcept_dt": "20260310", "rcept_no": "9"}
    sections = extract_opendart_note_sections(
        [
            ("heading", "주석 1. 회계정책"),
            ("paragraph", "매출 1 2 3 4 5 6 7 8 증가 " + "가" * 160),
            ("paragraph", "second"),
        ]
    )
    scored = prioritized_note_scored_rows(sections)
    assert scored[0][0] > scored[1][0]
    rendered = format_prioritized_note_sections(
        "005930.KS",
        report,
        sections,
        max_sections=1,
        max_paragraphs=1,
        include_link=True,
        scored_rows=scored,
    )
    assert "- Link: https://dart.fss.or.kr/dsaf001/main.do?rcpNo=9" in rendered
    assert f"- [score={scored[0][0]}] 주석 1. 회계정책:" in rendered
    assert rendered.count("- [score=") == 1
    assert "- second" in rendered  # coverage map still lists the second paragraph
    no_link = format_prioritized_note_sections(
        "005930.KS",
        report,
        sections,
        include_link=False,
    )
    assert "- Link:" not in no_link
