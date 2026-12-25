"""Purely syntactic symbol helpers for the US adapters.

Delegates the crypto-pair rules to ``mtd_shared.symbols`` so context-service
and TradingAgents share one canonical implementation.
"""

from __future__ import annotations

from mtd_shared.symbols import crypto_base

__all__ = ["crypto_base"]
