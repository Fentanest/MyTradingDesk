from __future__ import annotations

from service.providers.common import build_source_descriptor


def build_empty_source_descriptor_from_placeholder() -> dict:
    return build_source_descriptor(
        "OpenDART disclosures",
        "<recent_disclosures_dart unavailable: 403>",
        reliability_tier="High",
        noise_level="Low",
        market_relevance="High",
    )
