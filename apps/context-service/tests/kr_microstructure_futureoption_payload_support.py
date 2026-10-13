from __future__ import annotations

def build_domestic_futureoption_payloads() -> dict[str, dict]:
    return {
        "/api/domestic-fo/quote/ls-summary": {
            "source": "ls",
            "contract": "101V6000",
            "master": {"hname": "코스피200 선물 202606", "shcode": "101V6000"},
            "quote": {
                "hname": "코스피200 선물 202606",
                "price": "366.15",
                "change": "1.20",
                "diff": "0.33",
                "volume": 120034,
                "mgjv": 281100,
                "mgjvdiff": 340,
                "kospijisu": "365.80",
                "basis": "0.35",
            },
            "orderbook": {
                "bidho1": "366.10",
                "bidrem1": 12,
                "offerho1": "366.15",
                "offerrem1": 14,
            },
            "open_interest": {
                "summary": {"openyak": 281100},
                "rows": [{"dt": "20260523153000", "close": "366.15", "closeopenyak": 281100, "openupdn": 340}],
            },
        },
    }
