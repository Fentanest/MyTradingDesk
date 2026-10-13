from __future__ import annotations


def build_stock_futures_daily_payload() -> dict:
    """실제 `eqsfu_stk_bydd_trd` 응답 스키마를 따른다.

    종전 픽스처는 `BSE_STK_CD: "005930"` 처럼 **실제 API 에 없는 기초자산 코드 필드**를
    싣고 있었다. 그 덕에 코드 매칭 경로가 테스트에서만 성립했고, 프로덕션에서는
    영원히 0건이 나오는데도 스위트가 초록이었다. 실제 응답은 기초자산을 `PROD_NM`
    (`'삼성전자 선물'`)으로만 식별한다.
    """
    return {
        "ok": True,
        "payload": {
            "OutBlock_1": [
                {
                    "BAS_DD": "20260522",
                    "PROD_NM": "삼성전자 선물",
                    "MKT_NM": "정규",
                    "ISU_CD": "A5068000",
                    "ISU_NM": "삼성전자F 202606",
                    "TDD_CLSPRC": "74200",
                    "CMPPREVDD_PRC": "1200",
                    "FLUC_RT": "1.64",
                    "ACC_TRDVOL": "1250",
                    "OPNINT_QTY": "8300",
                    "MTRT_CNT": "202606",
                },
                {
                    # 다른 기초자산 — 이름 정확일치가 아니면 새어 들어온다.
                    "BAS_DD": "20260522",
                    "PROD_NM": "삼성전기 선물",
                    "MKT_NM": "정규",
                    "ISU_CD": "A5079000",
                    "ISU_NM": "삼성전기F 202606",
                    "TDD_CLSPRC": "99999",
                },
            ]
        },
    }
