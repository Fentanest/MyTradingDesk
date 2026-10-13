from __future__ import annotations

from us_broker_flow_render_support import render_institutional_broker_flow


def test_get_institutional_broker_flow_renders_unreplaceable_upgrade_actions(monkeypatch):
    rendered = render_institutional_broker_flow(monkeypatch)

    assert "Recent broker actions" in rendered
    assert "Tigress Financial" in rendered
