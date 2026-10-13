from __future__ import annotations


def build_fake_official_panel_payload() -> dict[str, dict]:
    return {
        "official_filings": {
            "kind": "official_filings",
            "title": "공시",
            "markdown": "official panel",
            "status": "ok",
            "sources": [
                {
                    "source": "SEC filing body",
                    "status": "ok",
                    "reliability_tier": "High",
                    "noise_level": "Low",
                    "market_relevance": "High",
                }
            ],
        }
    }
