from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG


def build_runtime_meta_ui_inputs():
    return {
        "analyst_options": [{"label": "Market", "value": "market"}],
        "research_depth_options": [{"label": "3", "value": 3}],
        "output_language_options": [{"label": "한국어", "value": "ko"}],
        "default_config": DEFAULT_CONFIG,
        "fetch_announcements_fn": lambda: [{"title": "notice"}],
    }
