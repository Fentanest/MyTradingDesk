from __future__ import annotations

from provider_boundaries_test_support import read_adapter_source


def test_context_service_kr_research_uses_local_official_boundary_for_dart_fallback():
    source = read_adapter_source("kr_research.py")
    assert "from .kr_official import get_recent_periodic_report_body_dart" in source
    assert "from .tradingagents_compat import" not in source
