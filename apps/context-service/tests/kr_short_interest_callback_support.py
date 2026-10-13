from __future__ import annotations

from kr_short_interest_response_support import FakeResponse


def build_short_interest_fake_get():
    payload = {
        "source": "ls",
        "short_sale_tr": "t1927",
        "loan_tr": "t1941",
        "short_sale_rows": [
            {"date": "20260523", "gm_vo": 12345, "gm_va": 250000000, "gm_per": "4.51", "gm_avg": 20251},
        ],
        "loan_rows": [
            {"date": "20260523", "upvolume": 1000, "dnvolume": 400, "tovolume": 50000, "tovoldif": 600, "tovalue": 123000000},
        ],
    }

    def fake_get(url, params=None, **kwargs):
        del params, kwargs
        if url.endswith("/api/domestic-stock/quote/short-loan/005930"):
            return FakeResponse(payload)
        raise AssertionError(f"unexpected url {url}")

    return fake_get
