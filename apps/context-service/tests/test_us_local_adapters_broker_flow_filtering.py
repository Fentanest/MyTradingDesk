from __future__ import annotations

from us_broker_flow_render_support import render_institutional_broker_flow


def test_get_institutional_broker_flow_does_not_duplicate_finnhub_recommendation_trend(monkeypatch):
    rendered = render_institutional_broker_flow(monkeypatch)

    assert "Analyst recommendation trend" not in rendered
