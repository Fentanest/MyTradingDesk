from __future__ import annotations


def build_short_sale_rank_payload() -> dict:
    return {
        "status": "success",
        "data": {
            "output": [
                {
                    "mksc_shrn_iscd": "000660",
                    "hts_kor_isnm": "SK하이닉스",
                    "ssts_cntg_qty": "22000",
                    "ssts_vol_rlim": "5.12",
                    "ssts_tr_pbmn_rlim": "4.22",
                    "avrg_prc": "201000",
                },
                {
                    "mksc_shrn_iscd": "005930",
                    "hts_kor_isnm": "삼성전자",
                    "ssts_cntg_qty": "12345",
                    "ssts_vol_rlim": "4.51",
                    "ssts_tr_pbmn_rlim": "3.21",
                    "avrg_prc": "73500",
                },
            ]
        },
    }
