"""The provider entry points share normalized row handling; only inputs differ."""
from copy import deepcopy

import pytest

from service.providers.kr_support import _enrich_kr_report_entries
from service.providers.us_support import _enrich_us_report_entries


@pytest.mark.parametrize("enrich,body_title,source,company,broker_source", [
    (
        lambda panel: _enrich_kr_report_entries(
            panel, normalized_ticker="EXM", default_company_name="Example Corp",
        ),
        "Periodic-report body", "OpenDART 본문", "Example Corp", "Naver 증권사 리포트",
    ),
    (
        lambda panel: _enrich_us_report_entries(panel, normalized_ticker="EXM"),
        "Official SEC filing body", "SEC 공시 본문", "EXM", "브로커 코멘터리 다이제스트",
    ),
])
def test_provider_report_rows_share_enrichment_and_preserve_supplied_values(
    enrich, body_title, source, company, broker_source,
):
    rows = [
        {"title": "Recommendation", "broker": "Research desk", "company": "EXM"},
        {"title": body_title, "published_at": "2026-05-15"},
        {"title": "Body excerpts"},
        {"title": "Body excerpts", "source": "Supplied source", "company": "Supplied company",
         "published_at": "2026-05-16"},
        "unstructured row",
    ]
    original = deepcopy(rows)
    panel = {"meta": {"report_entries": rows, "other": "preserved"}}
    assert enrich(panel) is panel
    entries = panel["meta"]["report_entries"]
    assert entries[0]["source"] == broker_source
    assert entries[0]["company"] == company
    assert entries[2]["source"] == source
    assert entries[2]["published_at"] == "2026-05-15"
    assert entries[3] == {**original[3]}
    assert entries[4] == "unstructured row"
    assert panel["meta"]["other"] == "preserved"
    assert rows == original  # Never rewrite the normalized input row dictionaries.
