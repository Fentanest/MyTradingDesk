from __future__ import annotations


def build_daily_short_sale_payload() -> dict:
    return {
        "status": "success",
        "data": {
            "output1": {
                "stck_bsop_date": "20260522",
                "ssts_cntg_qty": "12345",
                "ssts_vol_rlim": "4.51",
                "ssts_tr_pbmn": "987654321",
                "ssts_tr_pbmn_rlim": "3.21",
                "acml_ssts_cntg_qty": "54321",
                "acml_ssts_cntg_qty_rlim": "5.43",
            },
            "output2": [
                {
                    "stck_bsop_date": "20260522",
                    "ssts_cntg_qty": "12345",
                    "ssts_vol_rlim": "4.51",
                    "ssts_tr_pbmn_rlim": "3.21",
                },
                {
                    "stck_bsop_date": "20260521",
                    "ssts_cntg_qty": "10000",
                    "ssts_vol_rlim": "3.99",
                    "ssts_tr_pbmn_rlim": "2.88",
                },
            ],
        },
    }
