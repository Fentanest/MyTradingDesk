from __future__ import annotations

from common_panel_normalization_test_support import (
    normalize_financials_panel_with_existing_typed_meta,
)


def test_normalize_panel_contract_preserves_existing_typed_meta_lists_and_dicts():
    normalized = normalize_financials_panel_with_existing_typed_meta()

    assert normalized["meta"]["summary"] == "Snapshot"
    assert normalized["meta"]["highlights"] == ["기존 하이라이트"]
    assert normalized["meta"]["key_facts"][0]["value"] == "삼성전자"
    assert normalized["meta"]["statement_history_groups"][0]["id"] == "income_annual"
    assert normalized["meta"]["statement_format"]["unit_label"] == "백만원"
    assert normalized["meta"]["company_profile"]["ticker"] == "005930.KS"
