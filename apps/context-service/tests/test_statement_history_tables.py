from __future__ import annotations

from statement_history_build_support import build_dummy_statement_history_groups


def test_build_statement_history_groups_exposes_multi_period_statement_tables(monkeypatch):
    groups = build_dummy_statement_history_groups(monkeypatch)

    ids = {group["id"] for group in groups}
    assert "income_annual" in ids
    assert "balance_semiannual" in ids
    assert "cashflow_quarterly" in ids

    income_annual = next(group for group in groups if group["id"] == "income_annual")
    assert income_annual["title"] == "손익계산서"
    assert income_annual["granularity"] == "annual"
    assert income_annual["unit_label"] == "백만USD"
    assert income_annual["periods"] == ["2022", "2023", "2024", "2025", "2026"]
    assert [row["label"] for row in income_annual["rows"][:3]] == [
        "매출액",
        "매출총이익",
        "영업이익",
    ]
    assert any(row["label"] in {"EBITDA", "EBIT"} for row in income_annual["rows"][3:5])

    balance_semiannual = next(
        group for group in groups if group["id"] == "balance_semiannual"
    )
    assert balance_semiannual["periods"] == ["2025H1", "2025H2", "2026H1", "2026H2"]
