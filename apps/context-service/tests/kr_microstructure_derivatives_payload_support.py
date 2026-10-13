from __future__ import annotations

from kr_microstructure_stock_futures_payload_support import (
    build_stock_futures_daily_payload,
)
from kr_microstructure_stock_options_payload_support import (
    build_stock_options_daily_payload,
)


def build_stock_daily_snapshot_payload() -> dict:
    """코드→이름 해석용 일별 주식시세.

    파생 데이터셋에는 기초자산 코드가 없으므로, 코드로 들어온 요청을 이름으로
    바꾸려면 이 스냅샷이 필요하다(프로덕션도 같은 경로를 탄다).
    """
    return {
        "ok": True,
        "payload": {
            "OutBlock_1": [
                {
                    "BAS_DD": "20260522",
                    "ISU_CD": "005930",
                    "ISU_NM": "삼성전자",
                    "MKT_NM": "KOSPI",
                    "TDD_CLSPRC": "74200",
                },
                {
                    "BAS_DD": "20260522",
                    "ISU_CD": "009150",
                    "ISU_NM": "삼성전기",
                    "MKT_NM": "KOSPI",
                    "TDD_CLSPRC": "150000",
                },
            ]
        },
    }


def build_derivatives_daily_payloads() -> dict[str, dict]:
    return {
        "eqsfu_stk_bydd_trd": build_stock_futures_daily_payload(),
        "eqsop_bydd_trd": build_stock_options_daily_payload(),
        "stk_bydd_trd": build_stock_daily_snapshot_payload(),
    }
