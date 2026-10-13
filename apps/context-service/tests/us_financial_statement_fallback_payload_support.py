from __future__ import annotations


def build_fallback_statements() -> dict[str, str]:
    return {
        "income": "# Income\nrow1,row2",
        "balance": "# Balance\nrow1,row2",
        "cashflow": "# Cashflow\nrow1,row2",
    }
