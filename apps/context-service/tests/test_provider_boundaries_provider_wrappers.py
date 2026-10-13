from __future__ import annotations

from provider_boundaries_test_support import read_provider_source


def test_context_service_providers_do_not_import_tradingagents_dataflows_directly():
    for filename in ("kr.py", "us.py"):
        source = read_provider_source(filename)
        assert "tradingagents.dataflows" not in source
