from __future__ import annotations

from common_panel_meta_statement_metrics_test_support import (
    build_financials_panel_with_statement_metrics,
)


def test_build_panel_meta_extracts_statement_metrics():
    panel = build_financials_panel_with_statement_metrics()

    metrics = panel["meta"]["statement_metrics"]
    assert len(metrics) == 3
    assert metrics[0]["statement"] == "Income statement"
    assert metrics[0]["label"] == "Revenue"
    assert metrics[0]["value"] == "10조원"
