from __future__ import annotations


def build_domestic_futureoption_top_payload() -> dict:
    return {
        "rt_cd": "0",
        "output1": {
            "hts_kor_isnm": "코스피200",
            "unas_prpr": "365.20",
            "unas_prdy_vrss": "2.10",
            "unas_prdy_ctrt": "0.58",
            "unas_acml_vol": "998877",
            "futs_prpr": "366.15",
            "futs_prdy_vrss": "1.80",
            "futs_prdy_ctrt": "0.49",
            "hts_rmnn_dynu": "18",
        },
    }
