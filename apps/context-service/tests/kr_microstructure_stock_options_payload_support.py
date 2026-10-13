from __future__ import annotations


def build_stock_options_daily_payload() -> dict:
    """실제 `eqsop_bydd_trd` 응답 스키마 (기초자산은 `PROD_NM` 으로만 식별된다).

    종전 픽스처는 실제 응답을 보지 않고 만들어져 있었다: 미결제약정을
    `OPNINT_QTY`(실제는 `ACC_OPNINT_QTY`)로, 행사가를 `ACPR`(실제로는 그 컬럼이
    없고 `ISU_NM` 문자열에 들어 있다)로 두고, `IMP_VOLT`(내재변동성)는 아예
    없었으며 **콜만** 담고 있었다. 그래서 "체인을 앞쪽에서 자르면 KRX 가 콜을
    먼저 주므로 풋이 통째로 사라진다"는 실제 버그를 이 픽스처로는 잡을 수 없었다.
    실측 응답(000660 기준 420행 = 콜 210 / 풋 210)에 맞춰 다시 만들었다.
    """
    return {
        "ok": True,
        "payload": {
            "OutBlock_1": [
                # KRX 는 콜을 먼저 준다. 앞에서 자르면 풋이 전부 사라지는 배치.
                {
                    "BAS_DD": "20260522",
                    "PROD_NM": "삼성전자 옵션",
                    "RGHT_TP_NM": "CALL",
                    "ISU_CD": "B3968082",
                    "ISU_NM": "삼성전자 C 202606 75,000(  10)",
                    "TDD_CLSPRC": "2100",
                    "CMPPREVDD_PRC": "-50",
                    "IMP_VOLT": "31.20",
                    "ACC_TRDVOL": "4400",
                    "ACC_TRDVAL": "9240000",
                    "ACC_OPNINT_QTY": "12000",
                },
                {
                    "BAS_DD": "20260522",
                    "PROD_NM": "삼성전자 옵션",
                    "RGHT_TP_NM": "CALL",
                    "ISU_CD": "B3968083",
                    "ISU_NM": "삼성전자 C 202606 80,000(  10)",
                    "TDD_CLSPRC": "900",
                    "CMPPREVDD_PRC": "-40",
                    "IMP_VOLT": "29.80",
                    "ACC_TRDVOL": "1600",
                    "ACC_TRDVAL": "1440000",
                    "ACC_OPNINT_QTY": "8000",
                },
                {
                    "BAS_DD": "20260522",
                    "PROD_NM": "삼성전자 옵션",
                    "RGHT_TP_NM": "PUT",
                    "ISU_CD": "C3968082",
                    "ISU_NM": "삼성전자 P 202606 75,000(  10)",
                    "TDD_CLSPRC": "1750",
                    "CMPPREVDD_PRC": "120",
                    "IMP_VOLT": "35.60",
                    "ACC_TRDVOL": "3300",
                    "ACC_TRDVAL": "5775000",
                    "ACC_OPNINT_QTY": "9000",
                },
                {
                    # 거래는 없지만 미결제약정과 IV 는 남아 있는 종목.
                    "BAS_DD": "20260522",
                    "PROD_NM": "삼성전자 옵션",
                    "RGHT_TP_NM": "PUT",
                    "ISU_CD": "C3968083",
                    "ISU_NM": "삼성전자 P 202606 80,000(  10)",
                    "TDD_CLSPRC": "",
                    "CMPPREVDD_PRC": "",
                    "IMP_VOLT": "34.10",
                    "ACC_TRDVOL": "0",
                    "ACC_TRDVAL": "0",
                    "ACC_OPNINT_QTY": "1500",
                },
                # 다른 기초자산 — 매칭에서 걸러져야 한다.
                {
                    "BAS_DD": "20260522",
                    "PROD_NM": "삼성전기 옵션",
                    "RGHT_TP_NM": "CALL",
                    "ISU_CD": "B3968999",
                    "ISU_NM": "삼성전기 C 202606 100,000(  10)",
                    "TDD_CLSPRC": "10",
                    "ACC_TRDVOL": "999999",
                    "ACC_OPNINT_QTY": "999999",
                },
            ]
        },
    }
