from __future__ import annotations

from provider_boundaries_test_support import adapter_root


def test_context_service_no_longer_uses_tradingagents_compat_bridge():
    assert not (adapter_root() / "tradingagents_compat.py").exists()
