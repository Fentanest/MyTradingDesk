"""국민연금 대량보유 수치의 **원문 폴백** 회귀 고정.

배경(2026-08-18 실측): `majorstock.json` 은 corp별 대량보유 보고를 전체 이력이 아니라
최근 일부만 준다. 삼성전자는 삼성물산이 101번 신고하는 동안 국민연금 행이 응답 창
밖으로 밀려나, 국민연금 **최대 보유종목**(458,637,667주 · 7.68%)이 화면에서 통째로
사라져 있었다. 유니버스 561종 중 300종이 같은 자리에서 탈락했다.

여기서 고정하는 것:

1. 원문 XML 파싱이 ACODE/AUNIT 속성에서 보유수·보유비율을 꺼낸다.
2. **인코딩 선언을 믿지 않는다** — 오래된 문서는 헤더가 utf-8 이라도 실제는 CP949 다.
3. majorstock 이 국민연금 행을 못 준 corp 만 원문으로 되살린다(정상 corp는 그대로).
4. 원문에서 읽은 행이 majorstock 행과 같은 모양이라 하류가 구분 없이 먹는다.
"""

from __future__ import annotations

import io
import zipfile

import requests

from service.providers.adapters import kr_nps, kr_nps_report

# 삼성전자 2022-09-02 신고서(20220902000220)의 요약표 구조를 그대로 축약한 것.
SAMPLE_REPORT_XML = """<?xml version="1.0" encoding="utf-8"?>
<DOCUMENT>
<TABLE>
<TR><TD>보고자</TD><TE ACODE="RPT_RSP_NM">국민연금공단</TE></TR>
<TR><TD>발행회사명</TD><TE ACODE="CRP_NM">삼성전자(주)</TE>
    <TD>발행회사와의 관계</TD><TU AUNIT="FLT_CRP_RLT" AUNITVALUE="13">주주</TU></TR>
<TR><TD>보고구분</TD><TU AUNIT="RPT_DST1" AUNITVALUE="2">변동</TU></TR>
<TR><TD>직전 보고서</TD>
    <TE ACODE="SUM_BMT_CNT">518,509,578</TE><TE ACODE="SUM_BMT_RT">8.69</TE></TR>
<TR><TD>이번 보고서</TD>
    <TE ACODE="SUM_TMT_CNT">458,637,667</TE><TE ACODE="SUM_TMT_RT">7.68</TE></TR>
<TR><TD>보고사유</TD><TE ACODE="SUM_CHN_RWN">단순추가취득/처분</TE></TR>
<TR><TD>보유목적</TD><TU AUNIT="PUR_OWN" AUNITVALUE="03">일반투자</TU></TR>
</TABLE>
</DOCUMENT>
"""


def test_parses_holding_numbers_from_report_document() -> None:
    parsed = kr_nps_report.parse_major_holding_report(SAMPLE_REPORT_XML)
    assert parsed is not None
    assert parsed["filer"] == "국민연금공단"
    assert parsed["corp_name"] == "삼성전자(주)"
    assert parsed["stkqy"] == 458_637_667
    assert parsed["stkrt"] == 7.68
    assert parsed["prev_stkqy"] == 518_509_578
    assert parsed["prev_stkrt"] == 8.69
    assert parsed["report_resn"] == "단순추가취득/처분"
    assert parsed["report_dst"] == "변동"
    assert parsed["purpose"] == "일반투자"


def test_report_without_holding_numbers_is_rejected() -> None:
    """수치가 없는 문서를 0 이나 빈 보유로 싣지 않는다."""
    assert kr_nps_report.parse_major_holding_report("<DOCUMENT></DOCUMENT>") is None
    assert kr_nps_report.parse_major_holding_report("") is None


def test_decode_ignores_lying_xml_encoding_declaration() -> None:
    """**회귀 고정**: 오래된 신고서는 선언이 utf-8 이어도 실제 바이트가 CP949 다.

    실측: 삼성전자 2022-09-02 건은 UTF-8, 2021-11-03 / 2015-04-08 건은 CP949 로만
    디코드된다(셋 다 선언은 utf-8). `errors="ignore"` 로 뭉개면 숫자는 남지만
    보고자명이 깨져 "국민연금이 낸 신고인가" 판정이 조용히 실패한다.
    """
    cp949_bytes = SAMPLE_REPORT_XML.encode("cp949")
    decoded = kr_nps_report._decode_document(cp949_bytes)
    assert decoded is not None
    assert "국민연금공단" in decoded

    utf8_bytes = SAMPLE_REPORT_XML.encode("utf-8")
    decoded_utf8 = kr_nps_report._decode_document(utf8_bytes)
    assert decoded_utf8 is not None
    assert "국민연금공단" in decoded_utf8


def _zip_bytes(xml: str, *, encoding: str) -> bytes:
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as zf:
        zf.writestr("20220902000220.xml", xml.encode(encoding))
    return buffer.getvalue()


def test_document_rows_match_majorstock_row_shape(monkeypatch) -> None:
    """원문에서 만든 행이 majorstock 행과 같은 키·형식이라 하류가 구분 없이 먹는다."""
    def fake_list(params: dict) -> dict:
        assert params["pblntf_detail_ty"] == "D001"
        return {
            "total_page": 1,
            "list": [
                {
                    "corp_code": "00126380",
                    "flr_nm": "국민연금공단",
                    "rcept_no": "20220902000220",
                    "rcept_dt": "20220902",
                    "report_nm": "주식등의대량보유상황보고서(약식)",
                },
                {  # 다른 보고자 건은 걸러져야 한다.
                    "corp_code": "00126380",
                    "flr_nm": "삼성물산",
                    "rcept_no": "20260731000111",
                    "rcept_dt": "20260731",
                    "report_nm": "주식등의대량보유상황보고서(약식)",
                },
            ],
        }

    monkeypatch.setattr(
        kr_nps_report, "fetch_report_xml", lambda rcept_no, **_: SAMPLE_REPORT_XML
    )
    cache: dict = {}
    rows = kr_nps_report.nps_rows_from_documents(
        "00126380",
        list_fn=fake_list,
        is_nps=lambda name: "국민연금" in (name or ""),
        bgn_de="20200101",
        end_de="20260818",
        cache=cache,
    )
    assert len(rows) == 1
    row = rows[0]
    assert row["repror"] == "국민연금공단"
    assert row["rcept_dt"] == "2022-09-02"  # majorstock 은 하이픈 형식이다
    assert row["stkqy"] == "458,637,667"
    assert row["stkrt"] == "7.68"
    assert row["stkqy_irds"] == "-59,871,911"
    assert row["report_tp"] == "약식"
    assert row["rate_source"] == "document"
    # 접수된 공시는 불변 → 캐시에 남아 재조회하지 않는다.
    assert "20220902000220" in cache


def test_filer_mismatch_between_list_and_document_is_dropped(monkeypatch) -> None:
    """목록은 국민연금인데 원문 보고자가 다르면 싣지 않는다(다른 기관 수치 혼입 방지)."""
    other_filer_xml = SAMPLE_REPORT_XML.replace("국민연금공단", "블랙록")
    monkeypatch.setattr(
        kr_nps_report, "fetch_report_xml", lambda rcept_no, **_: other_filer_xml
    )
    rows = kr_nps_report.nps_rows_from_documents(
        "00126380",
        list_fn=lambda params: {
            "total_page": 1,
            "list": [
                {
                    "flr_nm": "국민연금공단",
                    "rcept_no": "20220902000220",
                    "rcept_dt": "20220902",
                    "report_nm": "주식등의대량보유상황보고서(약식)",
                }
            ],
        },
        is_nps=lambda name: "국민연금" in (name or ""),
        bgn_de="20200101",
        end_de="20260818",
        cache={},
    )
    assert rows == []


def test_fallback_runs_only_for_corps_majorstock_missed(monkeypatch) -> None:
    """**핵심 회귀 고정**: majorstock 이 준 corp 는 그대로 두고, 못 준 corp 만 원문으로 살린다."""
    majorstock_calls: list[str] = []
    document_calls: list[str] = []

    def fake_majorstock(corp_code: str) -> list[dict]:
        majorstock_calls.append(corp_code)
        if corp_code == "00164779":  # SK하이닉스 — majorstock 이 국민연금 행을 준다
            return [
                {
                    "rcept_no": "20240925000388",
                    "rcept_dt": "2024-09-25",
                    "corp_name": "SK하이닉스",
                    "report_tp": "약식",
                    "repror": "국민연금공단",
                    "stkqy": "53,477,083",
                    "stkrt": "7.35",
                    "stkrt_irds": "-0.06",
                    "stkqy_irds": "-456,915",
                    "report_resn": "보유목적 변경",
                    "rate_source": "majorstock",
                }
            ]
        return []  # 삼성전자 — 다른 보고자에 밀려 국민연금 행이 없다

    def fake_document(corp_code: str, **_) -> list[dict]:
        document_calls.append(corp_code)
        return [
            {
                "rcept_no": "20220902000220",
                "rcept_dt": "2022-09-02",
                "corp_name": "삼성전자(주)",
                "report_tp": "약식",
                "repror": "국민연금공단",
                "stkqy": "458,637,667",
                "stkrt": "7.68",
                "stkqy_irds": "-59,871,911",
                "stkrt_irds": "-1.01",
                "report_resn": "단순추가취득/처분",
                "rate_source": "document",
            }
        ]

    monkeypatch.setattr(kr_nps, "_nps_majorstock_rows", fake_majorstock)
    monkeypatch.setattr(kr_nps, "_nps_document_rows", fake_document)

    snapshot = kr_nps.build_holdings_from_universe(
        {"00126380": ["삼성전자", "005930"], "00164779": ["SK하이닉스", "000660"]},
        end_date="20260818",
        lookback_days=2421,
    )

    assert sorted(majorstock_calls) == ["00126380", "00164779"]
    assert document_calls == ["00126380"]  # 폴백은 누락분에만
    assert snapshot["document_recovered"] == 1

    by_code = {h["code"]: h for h in snapshot["holdings"]}
    assert set(by_code) == {"005930", "000660"}
    samsung = by_code["005930"]
    assert samsung["stkqy"] == 458_637_667
    assert samsung["stkrt"] == 7.68
    assert samsung["last_report_date"] == "20220902"
    assert samsung["rate_source"] == "document"
    assert by_code["000660"]["rate_source"] == "majorstock"


def test_below_five_percent_latest_report_stays_excluded(monkeypatch) -> None:
    """원문 폴백이 5% 이탈 종목을 되살리지는 않는다(5%룰 임계는 그대로)."""
    monkeypatch.setattr(kr_nps, "_nps_majorstock_rows", lambda corp_code: [])
    monkeypatch.setattr(
        kr_nps,
        "_nps_document_rows",
        lambda corp_code, **_: [
            {
                "rcept_no": "20260701000001",
                "rcept_dt": "2026-07-01",
                "corp_name": "한세실업",
                "report_tp": "약식",
                "repror": "국민연금공단",
                "stkqy": "1,903,897",
                "stkrt": "4.76",
                "report_resn": "단순추가취득/처분",
                "rate_source": "document",
            }
        ],
    )
    snapshot = kr_nps.build_holdings_from_universe(
        {"00161125": ["한세실업", "105630"]},
        end_date="20260818",
        lookback_days=2421,
    )
    assert snapshot["holdings"] == []


def test_connection_failure_is_retried_then_succeeds(monkeypatch) -> None:
    """**회귀 고정**: 원문 수집의 연결 실패는 재시도한다.

    폴백은 corp 수백 건을 병렬로 도는데 그 부하에서 DART 가 간헐적으로 connect
    timeout 을 낸다. 한 번 실패로 포기하면 그 corp 의 최신 신고를 못 읽어 한 단계
    오래된 수치가 실리거나 종목이 통째로 빠진다(재시도 없이 돌린 두 빌드가
    288종목 / 285종목으로 갈렸다).
    """
    attempts: list[int] = []

    class FakeResponse:
        content = _zip_bytes(SAMPLE_REPORT_XML, encoding="utf-8")

        def raise_for_status(self) -> None:
            return None

    def flaky_get(url, params=None, timeout=None):  # noqa: ANN001
        attempts.append(1)
        if len(attempts) < 3:
            raise requests.ConnectTimeout("connect timed out")
        return FakeResponse()

    monkeypatch.setattr(kr_nps_report, "_api_key", lambda: "key")
    monkeypatch.setattr(kr_nps_report.requests, "get", flaky_get)
    monkeypatch.setattr(kr_nps_report.time, "sleep", lambda _s: None)

    xml = kr_nps_report.fetch_report_xml("20220902000220")
    assert xml is not None and "국민연금공단" in xml
    assert len(attempts) == 3


def test_unreadable_response_is_not_retried(monkeypatch) -> None:
    """ZIP 파손처럼 재시도해도 같을 실패는 즉시 포기한다(무의미한 3배 부하 금지)."""
    attempts: list[int] = []

    class BrokenResponse:
        content = b"not-a-zip"

        def raise_for_status(self) -> None:
            return None

    def broken_get(url, params=None, timeout=None):  # noqa: ANN001
        attempts.append(1)
        return BrokenResponse()

    monkeypatch.setattr(kr_nps_report, "_api_key", lambda: "key")
    monkeypatch.setattr(kr_nps_report.requests, "get", broken_get)
    monkeypatch.setattr(kr_nps_report.time, "sleep", lambda _s: None)

    assert kr_nps_report.fetch_report_xml("20220902000220") is None
    assert len(attempts) == 1


def test_unresolved_reports_are_recorded_with_latest_flag(monkeypatch) -> None:
    """재시도하고도 못 읽은 신고는 기록된다 — 특히 **최신 신고**를 못 읽었는지.

    최신을 못 읽으면 그 corp 은 한 단계 과거 수치로 실린다. 조용히 넘기면 빌드마다
    종목 수가 흔들리는 이유를 아무도 모른다.
    """
    def only_older_succeeds(rcept_no: str, **_):
        return None if rcept_no == "20260701000001" else SAMPLE_REPORT_XML

    monkeypatch.setattr(kr_nps_report, "fetch_report_xml", only_older_succeeds)
    unresolved: list = []
    rows = kr_nps_report.nps_rows_from_documents(
        "00126380",
        list_fn=lambda params: {
            "total_page": 1,
            "list": [
                {"flr_nm": "국민연금공단", "rcept_no": "20260701000001",
                 "rcept_dt": "20260701", "report_nm": "주식등의대량보유상황보고서(약식)"},
                {"flr_nm": "국민연금공단", "rcept_no": "20220902000220",
                 "rcept_dt": "20220902", "report_nm": "주식등의대량보유상황보고서(약식)"},
            ],
        },
        is_nps=lambda name: "국민연금" in (name or ""),
        bgn_de="20200101",
        end_de="20260818",
        cache={},
        unresolved=unresolved,
    )
    # 최신을 못 읽었으니 한 단계 과거 신고가 대신 실린다 — 신고일은 그 값의 날짜다.
    assert len(rows) == 1
    assert rows[0]["rcept_dt"] == "2022-09-02"
    assert len(unresolved) == 1
    assert unresolved[0]["rcept_no"] == "20260701000001"
    assert unresolved[0]["latest"] is True
