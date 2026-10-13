from __future__ import annotations

from provider_boundaries_test_support import read_adapter_source


def test_context_service_kr_official_krx_and_microstructure_adapters_are_localized():
    for filename in ("kr_krx.py", "kr_official.py", "kr_research.py"):
        source = read_adapter_source(filename)
        assert "tradingagents.dataflows" not in source
        assert "from .tradingagents_compat import" not in source

    microstructure_source = read_adapter_source("kr_microstructure.py")
    assert "tradingagents.dataflows" not in microstructure_source
    assert "from .tradingagents_compat import" not in microstructure_source
