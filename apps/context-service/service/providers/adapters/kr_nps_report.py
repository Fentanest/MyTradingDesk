"""대량보유상황보고서 **원문**에서 국민연금 보유 수치를 읽는다.

## 왜 필요한가

`majorstock.json` 은 corp별 대량보유 보고를 **전체 이력이 아니라 최근 일부만** 준다
(페이지네이션도 없다 — `page_no=2` 를 줘도 같은 응답이다). 그래서 다른 보고자가
자주 신고하는 종목은 국민연금 행이 응답 창 밖으로 밀려난다.

실측(2026-08-18):

* 삼성전자 `majorstock.json` → 40행 **전부 삼성물산**, 기간 2024-10-25~2026-07-31.
  국민연금 행 0건.
* 그런데 `list.json`(D001) 전수는 국민연금 신고 **7건**(최신 2022-09-02)을 준다.
  삼성물산이 101번 신고하는 동안 국민연금 행이 밀려난 것이다.
* 그 결과 국민연금 **최대 보유종목**(458,637,667주 · 7.68% · 근사 126조)이 화면에서
  통째로 사라져 있었다. 유니버스 561종 중 300종이 같은 자리에서 탈락했고,
  표본 20종 조사에서 14종이 이 잘림이었다.

## 무엇을 하나

접수번호(`rcept_no`)로 신고서 원문(`document.xml`)을 받아 수치를 직접 읽는다.
원문에는 기계 판독용 `ACODE`/`AUNIT` 속성이 붙어 있어 텍스트 긁기보다 안정적이다.

    <TE ACODE="SUM_TMT_CNT">458,637,667</TE>   이번 보고서 보유주식등의 수
    <TE ACODE="SUM_TMT_RT">7.68</TE>           이번 보고서 보유비율

## 인코딩 함정 (반드시 유지할 것)

**XML 선언이 거짓말을 한다.** 오래된 문서도 헤더는 `encoding="utf-8"` 인데 실제
바이트는 CP949 다. 실측: 삼성전자 2022-09-02 건은 UTF-8, 2021-11-03 / 2015-04-08
건은 CP949 로만 디코드된다(셋 다 선언은 utf-8).

그러므로 **선언을 믿지 말고** UTF-8 strict → CP949 순으로 시도한다. `errors="ignore"`
로 뭉개면 숫자는 살아남지만 보고자명이 `οݰ` 같은 깨진 문자열이 되어
"국민연금이 낸 신고인가" 판정이 조용히 실패한다(검증에서 30건 중 2건이 이렇게
떨어졌다).
"""

from __future__ import annotations

import io
import logging
import re
import time
import zipfile
from typing import Any, Callable

import requests

from .kr_official import _BASE_URL, _api_key

logger = logging.getLogger(__name__)

# 원문 표의 기계 판독 속성. 값 셀은 ACODE, 코드형(선택지) 셀은 AUNIT 이다.
_ACODE_FIELDS = {
    "filer": "RPT_RSP_NM",       # 보고자명
    "corp_name": "CRP_NM",       # 발행회사명
    "prev_stkqy": "SUM_BMT_CNT",  # 직전 보고서 보유주식등의 수
    "prev_stkrt": "SUM_BMT_RT",   # 직전 보고서 보유비율
    "stkqy": "SUM_TMT_CNT",       # 이번 보고서 보유주식등의 수
    "stkrt": "SUM_TMT_RT",        # 이번 보고서 보유비율
    "report_resn": "SUM_CHN_RWN",  # 보고사유
}
_AUNIT_FIELDS = {
    "report_dst": "RPT_DST1",    # 보고구분(신규/변동/변경)
    "purpose": "PUR_OWN",        # 보유목적
}

# 지분공시 상세유형: D001 = 주식등의대량보유상황보고서(5%룰).
_DETAIL_LARGE_HOLDING = "D001"

# 원문을 뒤져 올릴 국민연금 신고 건수 상한(최신순). 현재 보유는 최신 1건이면
# 충분하고, 나머지는 화면의 변동 이력용이다. 과거 신고까지 전부 받으면 종목당
# 수십 콜이 되므로 제한한다.
_MAX_REPORTS_PER_CORP = 8


def _decode_document(payload: bytes) -> str | None:
    """DART 원문 바이트를 문자열로. **XML 선언의 encoding 을 믿지 않는다**(모듈 docstring)."""
    for encoding in ("utf-8", "cp949"):
        try:
            return payload.decode(encoding)
        except UnicodeDecodeError:
            continue
    logger.warning("NPS report document decode failed (utf-8/cp949 모두 실패)")
    return None


def fetch_report_xml(
    rcept_no: str,
    *,
    timeout_seconds: float = 30,
    retries: int = 3,
    backoff_seconds: float = 1.5,
) -> str | None:
    """접수번호로 신고서 원문 XML 을 받는다. 실패는 None(호출부가 건너뛰고 기록).

    **연결 실패는 재시도한다.** 폴백은 corp 수백 건을 병렬로 도는데, 그 부하에서
    DART 가 간헐적으로 connect timeout 을 낸다. 한 번 실패로 포기하면 그 corp 의
    최신 신고를 못 읽어 **한 단계 오래된 신고 수치가 대신 실리거나**(신고일은
    그 값의 날짜로 정직하게 표시되지만 최신이 아니다) 종목이 통째로 빠진다.
    실측: 재시도 없이 돌린 첫 빌드와 두 번째 빌드가 288종목 / 285종목으로 갈렸다.

    ZIP 파손·디코드 실패처럼 **재시도해도 같을 실패는 즉시 포기**한다.
    """
    key = _api_key()
    if not key or not rcept_no:
        return None
    last_error: Exception | None = None
    for attempt in range(max(1, retries)):
        try:
            resp = requests.get(
                f"{_BASE_URL}/document.xml",
                params={"crtfc_key": key, "rcept_no": rcept_no},
                timeout=timeout_seconds,
            )
            resp.raise_for_status()
            content = resp.content
        except requests.RequestException as exc:
            last_error = exc
            if attempt < retries - 1:
                time.sleep(backoff_seconds * (attempt + 1))
            continue
        try:
            with zipfile.ZipFile(io.BytesIO(content)) as zf:
                name = next(n for n in zf.namelist() if n.lower().endswith(".xml"))
                return _decode_document(zf.read(name))
        except Exception as exc:  # noqa: BLE001 - 응답 내용 문제는 재시도해도 같다
            logger.info("NPS report document unreadable for %s: %s", rcept_no, exc)
            return None
    logger.info(
        "NPS report document fetch failed for %s after %s attempts: %s",
        rcept_no, retries, last_error,
    )
    return None


def _cell(xml: str, attribute: str, code: str) -> str | None:
    match = re.search(rf'{attribute}="{code}"[^>]*>(.*?)</T[EUD]>', xml, re.S)
    if not match:
        return None
    text = re.sub(r"<[^>]+>", " ", match.group(1))
    return " ".join(text.split()).strip() or None


def _num(text: str | None) -> float | None:
    if text is None:
        return None
    cleaned = text.replace(",", "").replace("%", "").strip()
    if not cleaned or cleaned in {"-", "--"}:
        return None
    try:
        return float(cleaned)
    except ValueError:
        return None


def parse_major_holding_report(xml: str) -> dict[str, Any] | None:
    """대량보유상황보고서 원문 → 요약 수치. 보유주식수·보유비율이 없으면 None."""
    if not xml:
        return None
    parsed: dict[str, Any] = {
        key: _cell(xml, "ACODE", code) for key, code in _ACODE_FIELDS.items()
    }
    parsed.update(
        {key: _cell(xml, "AUNIT", code) for key, code in _AUNIT_FIELDS.items()}
    )
    stkqy = _num(parsed.get("stkqy"))
    stkrt = _num(parsed.get("stkrt"))
    if stkqy is None or stkrt is None:
        return None
    return {
        "filer": parsed.get("filer"),
        "corp_name": parsed.get("corp_name"),
        "stkqy": stkqy,
        "stkrt": stkrt,
        "prev_stkqy": _num(parsed.get("prev_stkqy")),
        "prev_stkrt": _num(parsed.get("prev_stkrt")),
        "report_resn": parsed.get("report_resn") or "",
        "report_dst": parsed.get("report_dst") or "",
        "purpose": parsed.get("purpose") or "",
    }


def _as_majorstock_row(
    parsed: dict[str, Any],
    *,
    corp_code: str,
    rcept_no: str,
    rcept_dt: str,
    report_nm: str,
) -> dict[str, Any]:
    """원문 파싱 결과를 `majorstock.json` 행 모양으로 맞춘다.

    하류(`_holding_from_rows`)가 두 출처를 구분 없이 먹을 수 있어야 하므로 키·형식
    (숫자도 문자열, 날짜는 하이픈)을 majorstock 실측 스키마에 맞춘다. `rate_source`
    만 추가로 달아 화면이 출처를 밝힐 수 있게 한다.
    """
    stkqy = parsed["stkqy"]
    stkrt = parsed["stkrt"]
    prev_qty = parsed.get("prev_stkqy")
    prev_rate = parsed.get("prev_stkrt")
    date = rcept_dt if "-" in rcept_dt else f"{rcept_dt[:4]}-{rcept_dt[4:6]}-{rcept_dt[6:8]}"
    return {
        "rcept_no": rcept_no,
        "rcept_dt": date,
        "corp_code": corp_code,
        "corp_name": parsed.get("corp_name") or "",
        "report_tp": "약식" if "약식" in (report_nm or "") else (parsed.get("report_dst") or ""),
        "repror": parsed.get("filer") or "국민연금공단",
        "stkqy": f"{stkqy:,.0f}",
        "stkqy_irds": f"{stkqy - prev_qty:,.0f}" if prev_qty is not None else "-",
        "stkrt": f"{stkrt}",
        "stkrt_irds": f"{round(stkrt - prev_rate, 2)}" if prev_rate is not None else "-",
        "ctr_stkqy": "-",
        "ctr_stkrt": "-",
        "report_resn": parsed.get("report_resn") or "",
        "rate_source": "document",
    }


def nps_rows_from_documents(
    corp_code: str,
    *,
    list_fn: Callable[[dict], dict],
    is_nps: Callable[[str | None], bool],
    bgn_de: str,
    end_de: str,
    cache: dict[str, Any] | None = None,
    max_reports: int = _MAX_REPORTS_PER_CORP,
    unresolved: list[dict[str, Any]] | None = None,
) -> list[dict[str, Any]]:
    """corp의 국민연금 대량보유 신고를 **원문에서** 읽어 majorstock 행 모양으로 반환.

    `majorstock.json` 이 국민연금 행을 못 준 corp 에만 쓰는 폴백이다.
    `cache` 는 `{rcept_no: 파싱결과}` — 접수된 신고서는 불변이라 **영구 캐시**다
    (한 번 읽은 건 다시 내려받지 않는다).

    `unresolved` 를 주면 재시도까지 하고도 못 읽은 신고를 거기 적는다. 특히
    **가장 최신 신고를 못 읽은 경우**(`latest=True`)는 그 corp 의 현재 지분율 대신
    한 단계 오래된 신고 수치가 실린다는 뜻이라, 호출부가 그 수를 밖으로 알린다.
    """
    filings: list[dict[str, Any]] = []
    page = 1
    while page <= 5:  # D001은 corp당 수백 건을 넘지 않는다(삼성전자 114건/2페이지).
        payload = list_fn(
            {
                "corp_code": corp_code,
                "bgn_de": bgn_de,
                "end_de": end_de,
                "pblntf_detail_ty": _DETAIL_LARGE_HOLDING,
                "page_no": page,
                "page_count": 100,
            }
        )
        rows = payload.get("list") or []
        filings.extend(r for r in rows if is_nps(r.get("flr_nm")))
        total_page = int(payload.get("total_page") or 1)
        if page >= total_page:
            break
        page += 1

    if not filings:
        return []

    filings.sort(key=lambda r: r.get("rcept_dt") or "", reverse=True)
    out: list[dict[str, Any]] = []
    for index, filing in enumerate(filings[:max_reports]):
        rcept_no = filing.get("rcept_no") or ""
        if not rcept_no:
            continue

        def _note_unresolved(reason: str) -> None:
            if unresolved is None:
                return
            unresolved.append(
                {
                    "corp_code": corp_code,
                    "rcept_no": rcept_no,
                    "rcept_dt": filing.get("rcept_dt") or "",
                    # 목록의 첫 건(=최신 신고)을 못 읽었는가. 이게 True 면 그 corp 은
                    # 최신 수치가 아니라 한 단계 과거 수치로 실린다.
                    "latest": index == 0,
                    "reason": reason,
                }
            )

        parsed = cache.get(rcept_no) if cache is not None else None
        if parsed is None:
            xml = fetch_report_xml(rcept_no)
            parsed = parse_major_holding_report(xml) if xml else None
            if parsed is None:
                _note_unresolved("fetch_or_parse_failed")
                continue
            # 보고자 재확인 — list.json 의 flr_nm 과 원문 보고자가 갈리는 일은 없어야
            # 하지만, 갈리면 다른 기관 수치를 국민연금으로 싣는 사고다. 막는다.
            if not is_nps(parsed.get("filer")):
                logger.info(
                    "NPS report %s filer mismatch: list=%s doc=%s",
                    rcept_no, filing.get("flr_nm"), parsed.get("filer"),
                )
                _note_unresolved("filer_mismatch")
                continue
            if cache is not None:
                cache[rcept_no] = parsed
        out.append(
            _as_majorstock_row(
                parsed,
                corp_code=corp_code,
                rcept_no=rcept_no,
                rcept_dt=filing.get("rcept_dt") or "",
                report_nm=filing.get("report_nm") or "",
            )
        )
    return out
