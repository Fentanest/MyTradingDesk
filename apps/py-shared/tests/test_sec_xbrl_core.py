from __future__ import annotations

import pytest
from mtd_shared.sec_xbrl_core import (
    SEC_STATEMENT_LINE_ITEMS,
    clean_sec_text,
    companyfacts_rows,
    fact_sort_key,
    filing_document_path,
    find_latest_filing,
    fiscal_period_rank,
    format_fact_value,
    format_filing_body_snapshot,
    format_financial_statement_details,
    format_note_section_analysis,
    normalize_us_ticker,
    ordered_blocks_from_html,
    parse_company_ticker_map,
    parse_sec_date,
    recent_filing_rows,
    select_filing_fact_row,
    select_previous_fact_row,
)


def _fact_row(**overrides):
    row = {
        "end": "2026-01-31",
        "val": 1000,
        "fy": 2025,
        "fp": "Q1",
        "form": "10-Q",
        "filed": "2026-02-01",
        "accn": "0000000001-26-000001",
        "frame": "CY2025Q4",
    }
    row.update(overrides)
    return row


def _facts_payload() -> dict:
    return {
        "cik": "0000320193",
        "facts": {
            "us-gaap": {
                "Revenues": {
                    "units": {
                        "USD": [
                            _fact_row(end="2026-01-31", val=124_300_000_000, filed="2026-02-01"),
                            _fact_row(
                                end="2025-09-30",
                                val=119_600_000_000,
                                fy=2025,
                                fp="Q3",
                                filed="2025-10-31",
                                accn="0000000001-25-000009",
                            ),
                        ]
                    }
                },
                "NetIncomeLoss": {
                    "units": {
                        "USD": [
                            _fact_row(end="2026-01-31", val=33_900_000_000, filed="2026-02-01"),
                        ]
                    }
                },
            },
            "dei": {
                "EntityCommonStockSharesOutstanding": {
                    "units": {"shares": [_fact_row(end="2026-02-10", val=15_000_000_000)]}
                }
            },
        },
    }


def test_ticker_and_period_normalization() -> None:
    assert normalize_us_ticker(" aapl ") == "AAPL"
    assert normalize_us_ticker("0700.hk") == "0700"
    assert normalize_us_ticker("brk.b") == "BRK-B"
    assert fiscal_period_rank("fy") == 5
    assert fiscal_period_rank(" Q4 ") == 4
    assert fiscal_period_rank("unknown") == 0


def test_parse_sec_date_accepts_iso_and_compact() -> None:
    assert parse_sec_date("2026-02-01") is not None
    assert parse_sec_date("20260201") is not None
    assert parse_sec_date("not-a-date") is None
    assert parse_sec_date("") is None


def test_companyfacts_rows_flattens_taxonomies_and_units() -> None:
    rows = companyfacts_rows(
        _facts_payload(),
        ("Revenues", "EntityCommonStockSharesOutstanding"),
    )
    assert [(row["_taxonomy"], row["_concept"], row["_unit"]) for row in rows] == [
        ("us-gaap", "Revenues", "USD"),
        ("us-gaap", "Revenues", "USD"),
        ("dei", "EntityCommonStockSharesOutstanding", "shares"),
    ]
    assert rows[0]["val"] == 124_300_000_000
    # Non-dict payloads and malformed taxonomy/units are ignored.
    assert companyfacts_rows({}, ("Revenues",)) == []


def test_fact_sort_key_prefers_unframed_and_latest_period() -> None:
    framed = _fact_row(frame="CY2025Q4")
    unframed = _fact_row(frame="")
    assert fact_sort_key(unframed) > fact_sort_key(framed)
    older = _fact_row(end="2025-10-31", fy=2024, fp="FY")
    newer = _fact_row(end="2026-01-31", fy=2025, fp="Q1")
    assert fact_sort_key(newer) > fact_sort_key(older)


def test_select_filing_fact_row_prefers_accession_then_form_and_cutoff() -> None:
    rows = [
        _fact_row(accn="0001-26-000001", form="10-Q", filed="2026-02-01", end="2026-01-31"),
        _fact_row(accn="0001-26-000002", form="10-K", filed="2026-01-15", end="2025-12-31"),
        _fact_row(accn="0001-26-000003", form="10-Q", filed="2026-04-01", end="2026-03-31"),
    ]
    filing = {
        "accessionNumber": "0001-26-000002",
        "form": "10-K",
        "filingDate": "2026-01-15",
    }
    chosen = select_filing_fact_row(rows, filing, "2026-02-15")
    assert chosen is rows[1]

    # Rows filed after the cutoff are excluded.
    assert select_filing_fact_row(rows, filing, "2026-01-10") is None
    assert select_filing_fact_row([], filing) is None


def test_select_previous_fact_row_requires_earlier_period_and_same_unit_concept() -> None:
    current = _fact_row(
        end="2026-03-31",
        filed="2026-05-01",
        form="10-Q",
        accn="0001-26-000010",
        _concept="Revenues",
        _unit="USD",
    )
    prior_q = _fact_row(
        end="2025-12-31",
        filed="2026-02-01",
        form="10-Q",
        accn="0001-26-000001",
        _concept="Revenues",
        _unit="USD",
    )
    prior_annual = _fact_row(
        end="2025-09-30",
        filed="2025-11-01",
        form="10-K",
        accn="0001-25-000020",
        _concept="Revenues",
        _unit="USD",
    )
    future = _fact_row(
        end="2026-03-31",
        filed="2026-06-01",
        form="10-Q",
        accn="0001-26-000099",
        _concept="Revenues",
        _unit="USD",
    )
    other_unit = _fact_row(
        end="2025-12-31",
        filed="2026-02-01",
        form="10-Q",
        _concept="Revenues",
        _unit="EUR",
    )
    rows = [current, prior_q, prior_annual, future, other_unit]
    assert select_previous_fact_row(rows, current) is prior_q
    assert select_previous_fact_row([current, prior_annual], current) is prior_annual
    assert select_previous_fact_row([current], current) is None


def test_format_fact_value_currency_shares_and_fallbacks() -> None:
    assert format_fact_value(1234, "USD") == "$1,234"
    assert format_fact_value(1234.5, "USD") == "$1,234.50"
    assert format_fact_value(12.5, "USD/shares") == "$12.50/share"
    assert format_fact_value(1500, "shares") == "1,500 shares"
    assert format_fact_value(1500, "EUR") == "1,500 EUR"
    assert format_fact_value(12.25, "EUR") == "12.25 EUR"
    assert format_fact_value(None, "USD") == "-"
    assert format_fact_value("", "USD") == "-"
    assert format_fact_value("n/a", "USD") == "n/a"


def test_parse_company_ticker_map_supports_json_shapes() -> None:
    shaped = {
        "fields": ["cik", "name", "ticker"],
        "data": [
            [320193, "Apple Inc.", "aapl "],
            [789019, "Microsoft", "MSFT"],
            [1, "Bad", ""],
            ["bad", "Bad", "BAD"],
        ],
    }
    assert parse_company_ticker_map(shaped) == {
        "AAPL": {"ticker": "AAPL", "title": "Apple Inc.", "cik": "0000320193"},
        "MSFT": {"ticker": "MSFT", "title": "Microsoft", "cik": "0000789019"},
    }
    entries = {
        "0": {"cik_str": 320193, "ticker": "aapl", "title": "Apple Inc."},
        "1": {"cik_str": "789019", "ticker": "MSFT"},
        "2": {"cik_str": "", "ticker": "NOCIK"},
    }
    assert parse_company_ticker_map(entries) == {
        "AAPL": {"ticker": "AAPL", "title": "Apple Inc.", "cik": "0000320193"},
        "MSFT": {"ticker": "MSFT", "title": "MSFT", "cik": "0000789019"},
    }
    assert parse_company_ticker_map(None) == {}


def test_recent_filing_rows_and_find_latest_filing() -> None:
    payload = {
        "filings": {
            "recent": {
                "accessionNumber": ["0001-26-000002", "0001-26-000001", "0001-25-000009"],
                "form": ["10-Q", "8-K", "10-Q"],
                "filingDate": ["2026-02-01", "2026-03-01", "2025-11-01"],
                "acceptanceDateTime": ["2026-02-01T10:00:00Z", "2026-03-01T10:00:00Z", "2025-11-01T10:00:00Z"],
                "primaryDocument": ["q1.htm", "8k.htm", "q4.htm"],
            }
        }
    }
    rows = recent_filing_rows(payload)
    assert [row["accessionNumber"] for row in rows] == [
        "0001-26-000002",
        "0001-26-000001",
        "0001-25-000009",
    ]
    assert recent_filing_rows({}) == []

    meta = {"ticker": "AAPL", "title": "Apple Inc.", "cik": "0000320193"}
    latest = find_latest_filing(payload, ("10-Q",), meta)
    assert latest is not None
    assert latest["accessionNumber"] == "0001-26-000002"
    assert latest["_company_meta"] == meta

    # Cutoff excludes the 2026 filing, leaving the 2025 10-Q.
    older = find_latest_filing(payload, ("10-Q",), meta, "2025-12-31")
    assert older is not None
    assert older["accessionNumber"] == "0001-25-000009"
    assert find_latest_filing(payload, ("10-K",), meta) is None


def test_filing_document_path_assembles_without_host() -> None:
    filing = {
        "_company_meta": {"cik": "0000320193"},
        "accessionNumber": "0000320193-26-000001",
        "primaryDocument": "aapl-20260131.htm",
    }
    assert filing_document_path(filing) == "320193/000032019326000001/aapl-20260131.htm"
    assert filing_document_path({"_company_meta": {"cik": "0000320193"}}) is None


def test_clean_sec_text_unescapes_and_collapses_whitespace() -> None:
    assert clean_sec_text("  A&amp;B\n\t  C  ") == "A&B C"
    assert clean_sec_text(None or "") == ""


def test_ordered_blocks_default_and_source_variants() -> None:
    html_text = """
    <html><body>
      <h1>Item 1. Business Overview and Segment Information</h1>
      <p>Revenue increased by 12% driven by demand and margin expansion across all regions.</p>
      <p>Revenue increased by 12% driven by demand and margin expansion across all regions.</p>
      <p>tiny</p>
      <table><tr><td>Ignored table content that is long enough to be skipped entirely.</td></tr></table>
      <script>var ignored = "long enough script content to be skipped entirely";</script>
    </body></html>
    """
    default_blocks = ordered_blocks_from_html(html_text)
    assert default_blocks[0] == {
        "kind": "heading",
        "text": "Item 1. Business Overview and Segment Information",
    }
    # Default variant does not deduplicate and drops short text/tables.
    assert [block["kind"] for block in default_blocks] == ["heading", "paragraph", "paragraph"]
    assert default_blocks[1]["text"] == default_blocks[2]["text"]
    assert all("Ignored" not in block["text"] for block in default_blocks)

    source_blocks = ordered_blocks_from_html(
        html_text,
        parser="lxml",
        decompose_tags=("script", "style", "ix:header", "noscript"),
        block_tags=("h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "td", "li"),
        min_text_length=0,
        max_heading_length=180,
        min_paragraph_length=40,
        max_paragraph_length=1800,
        dedupe=True,
        include_disclosure_markers=False,
        uppercase_heading_only=True,
    )
    assert len(source_blocks) == 3
    assert source_blocks[0] == {
        "kind": "heading",
        "text": "Item 1. Business Overview and Segment Information",
    }
    assert source_blocks[1]["kind"] == "paragraph"
    # The source variant keeps table-cell text and deduplicates repeated paragraphs.
    assert source_blocks[2] == {
        "kind": "paragraph",
        "text": "Ignored table content that is long enough to be skipped entirely.",
    }

    uppercase_heading = ordered_blocks_from_html(
        "<p>RISK FACTORS</p><p>" + "x" * 50 + "</p>",
        parser="lxml",
        min_text_length=0,
        min_paragraph_length=40,
        dedupe=True,
        include_disclosure_markers=False,
        uppercase_heading_only=True,
    )
    assert uppercase_heading[0] == {"kind": "heading", "text": "RISK FACTORS"}
    assert uppercase_heading[1]["kind"] == "paragraph"


def test_format_filing_body_snapshot_scores_and_limits_blocks() -> None:
    blocks = [
        {"kind": "heading", "text": "Item 1. Business"},
        {"kind": "paragraph", "text": "Revenue margin demand 123 " + "x" * 240},
        {"kind": "paragraph", "text": "Plain narrative without numeric detail"},
    ]
    result = format_filing_body_snapshot(
        "AAPL",
        {
            "form": "10-Q",
            "filingDate": "2026-02-01",
            "accessionNumber": "0000320193-26-000001",
        },
        "https://example.test/Archives/aapl.htm",
        "<html></html>",
        max_headings=4,
        max_paragraphs=1,
        ordered_blocks_fn=lambda _html: blocks,
    )
    assert "## Official SEC filing body snapshot for AAPL" in result
    assert "- Form: 10-Q" in result
    assert "- Source: https://example.test/Archives/aapl.htm" in result
    assert "### Headings discovered\n- Item 1. Business" in result
    assert result.count("Revenue margin demand 123") == 1
    assert "Plain narrative" not in result


def test_format_note_section_analysis_and_none_fallback() -> None:
    blocks = [
        {"kind": "heading", "text": "Note 1. Revenue"},
        {"kind": "paragraph", "text": "Revenue increased by 12% with demand margin " + "x" * 80},
    ]
    result = format_note_section_analysis(
        "AAPL",
        {"form": "10-K", "filingDate": "2026-02-01", "accessionNumber": "0000320193-26-000002"},
        "https://example.test/Archives/10k.htm",
        "<html></html>",
        ordered_blocks_fn=lambda _html: blocks,
    )
    assert result is not None
    assert "## Dedicated SEC 10-Q / 10-K note-section analysis for AAPL" in result
    assert "- Note sections identified: 1" in result
    assert "### Identified note headings\n- Note 1. Revenue" in result
    assert "#### Note 1. Revenue" in result

    assert (
        format_note_section_analysis(
            "AAPL",
            {"form": "10-K"},
            "https://example.test/Archives/10k.htm",
            "<html></html>",
            ordered_blocks_fn=lambda _html: [{"kind": "paragraph", "text": "plain"}],
        )
        is None
    )


def test_format_financial_statement_details_matches_and_formats() -> None:
    payload = _facts_payload()
    filing = {
        "form": "10-Q",
        "filingDate": "2026-02-01",
        "accessionNumber": "0000000001-26-000001",
    }
    company_meta = {"ticker": "AAPL", "title": "Apple Inc.", "cik": "0000320193"}
    result = format_financial_statement_details(
        "AAPL",
        company_meta,
        filing,
        payload,
        curr_date="2026-02-15",
        source_url="https://example.test/companyfacts.json",
    )
    assert result is not None
    assert "## Official SEC XBRL detailed financial statements for AAPL" in result
    assert "- Company: Apple Inc." in result
    assert "- Matched line items: 2" in result
    assert "- Revenue = $124,300,000,000 (concept: us-gaap:Revenues, period end: 2026-01-31, prev: $119,600,000,000 @ 2025-09-30)" in result
    assert "- Net income = $33,900,000,000 (concept: us-gaap:NetIncomeLoss, period end: 2026-01-31)" in result
    assert "### Income statement" in result
    assert len(SEC_STATEMENT_LINE_ITEMS) == 3

    assert (
        format_financial_statement_details(
            "AAPL",
            company_meta,
            filing,
            {"facts": {}},
            curr_date="2026-02-15",
            source_url="https://example.test/companyfacts.json",
        )
        is None
    )


def test_custom_callbacks_can_override_statement_rendering() -> None:
    calls = []
    result = format_financial_statement_details(
        "AAPL",
        {"title": "Apple"},
        {"form": "10-Q", "filingDate": "2026-02-01"},
        {},
        source_url="https://example.test/facts",
        statement_line_items={"Custom": [("Metric", ("X",))]},
        companyfacts_rows_fn=lambda payload, concepts: calls.append(("rows", tuple(concepts))) or [{"_concept": "X"}],
        select_filing_fact_row_fn=lambda rows, filing, curr_date: rows[0],
        select_previous_fact_row_fn=lambda rows, current: None,
        format_fact_value_fn=lambda value, unit: "VALUE",
    )
    assert calls == [("rows", ("X",))]
    assert result is not None
    assert "- Metric = VALUE (concept: None:X, period end: ?)" in result
    assert "- Matched line items: 1" in result


@pytest.mark.parametrize("missing_key", ["form", "filingDate"])
def test_format_note_section_handles_missing_filing_fields(missing_key) -> None:
    filing = {"form": "10-K", "filingDate": "2026-02-01", "accessionNumber": "A"}
    filing.pop(missing_key)
    blocks = [
        {"kind": "heading", "text": "Note 1. Revenue"},
        {"kind": "paragraph", "text": "Revenue increased by 12% " + "x" * 80},
    ]
    result = format_note_section_analysis(
        "AAPL",
        filing,
        "https://example.test/doc",
        "",
        ordered_blocks_fn=lambda _html: blocks,
    )
    assert result is not None
    expected_label = "Form" if missing_key == "form" else "Filing date"
    assert f"- {expected_label}: ?" in result
