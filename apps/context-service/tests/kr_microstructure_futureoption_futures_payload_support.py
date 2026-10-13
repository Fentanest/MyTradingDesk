from __future__ import annotations


def build_domestic_futureoption_futures_payload() -> dict:
    return {
        "rt_cd": "0",
        "output": [
            {
                "hts_kor_isnm": "코스피200 선물 202606",
                "futs_prpr": "366.15",
                "futs_prdy_vrss": "1.80",
                "futs_prdy_ctrt": "0.49",
                "acml_vol": "112233",
                "hts_otst_stpl_qty": "445566",
            },
            {
                "hts_kor_isnm": "코스피200 선물 202609",
                "futs_prpr": "367.00",
                "futs_prdy_vrss": "1.45",
                "futs_prdy_ctrt": "0.40",
                "acml_vol": "7788",
                "hts_otst_stpl_qty": "9900",
            },
        ],
    }
