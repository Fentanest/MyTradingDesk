from __future__ import annotations


def build_daily_loan_payload() -> dict:
    return {
        "status": "success",
        "data": {
            "output1": [
                {
                    "bsop_date": "20260522",
                    "new_stcn": "1000",
                    "rdmp_stcn": "400",
                    "prdy_rmnd_vrss": "600",
                    "rmnd_stcn": "5000",
                    "rmnd_amt": "123000000",
                },
                {
                    "bsop_date": "20260521",
                    "new_stcn": "900",
                    "rdmp_stcn": "450",
                    "prdy_rmnd_vrss": "450",
                    "rmnd_stcn": "4400",
                    "rmnd_amt": "120000000",
                },
            ]
        },
    }
