from __future__ import annotations


def build_restart_request():
    return {
        "ticker": "NVDA",
        "analysis_date": "2026-05-26",
        "checkpoint_enabled": False,
        "clear_checkpoints": True,
    }
