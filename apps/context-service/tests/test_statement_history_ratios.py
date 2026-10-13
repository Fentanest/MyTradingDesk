from __future__ import annotations

from statement_history_build_support import build_dummy_statement_history_groups


def test_build_statement_history_groups_exposes_ratio_series(monkeypatch):
    groups = build_dummy_statement_history_groups(monkeypatch)

    ids = {group["id"] for group in groups}
    assert "profitability_annual" in ids
    assert "growth_quarterly" in ids
    assert "stability_semiannual" in ids

    stability_annual = next(group for group in groups if group["id"] == "stability_annual")
    assert [series["label"] for series in stability_annual["series"]] == [
        "부채비율",
        "유동비율",
        "이자보상비율",
    ]
    assert stability_annual["series"][2]["unit_label"] == "배"

    growth_quarterly = next(group for group in groups if group["id"] == "growth_quarterly")
    revenue_growth = growth_quarterly["series"][0]["values"]
    assert revenue_growth[0] is None
    assert revenue_growth[4] is not None
