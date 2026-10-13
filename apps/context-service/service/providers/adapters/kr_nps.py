"""국민연금공단(NPS) 국내주식 지분공시 애그리게이터.

OpenDART 지분공시(pblntf_ty=D) 중 국민연금공단이 신고자(flr_nm)인 건을 훑어
`대량보유 상황보고(majorstock.json)`의 구조화 수치(지분율/보유주식수/증감/사유)로
국민연금의 국내주식 5%+ 보유 현황과 일자별 변동내역을 만든다.

규칙성(실측 근거):
* 국민연금 신고자 문자열은 예외 없이 정확히 ``국민연금공단`` 하나다.
* 지분공시 리포트는 ``주식등의대량보유상황보고서(약식)``(5%룰, 지분율 원천)과
  ``임원ㆍ주요주주특정증권등소유상황보고서``(주요주주) 두 종류로 나온다.
* ``majorstock.json``(대량보유 상황보고)은 corp별로 보고자(repror)·보유주식수(stkqy)·
  보유비율(stkrt)·증감(stkqy_irds/stkrt_irds)·보고사유(report_resn) 이력을 준다.

한계: DART는 5% 미만 보유분을 공시하지 않으므로 여기서 만들 수 있는 것은
"국민연금 5%+ 대량보유 종목의 지분율/보유수/변동" 뿐이다. 전체 포트폴리오
비중이 아니라 "5%+ 유니버스 한정 근사 비중"임을 소비 계층에서 반드시 표기한다.
"""

from __future__ import annotations

import concurrent.futures
import logging
import threading
import time
from typing import Callable

from . import kr_nps_report
from .kr_official import _api_key, _ensure_corp_codes, _request_json


def _request_json_retry(path: str, params: dict, *, retries: int = 2, backoff: float = 0.6, **kwargs):
    """DART 호출 재시도. 넓은 창 대량빌드에서 순간 스로틀/타임아웃을 흡수한다.
    데이터 없음(013 등, allow_no_data)은 정상 페이로드라 재시도 안 함."""
    last: Exception | None = None
    for attempt in range(retries):
        try:
            return _request_json(path, params, **kwargs)
        except Exception as exc:  # noqa: BLE001 - 연결/타임아웃/일시적 오류만 재시도
            last = exc
            if attempt < retries - 1:
                time.sleep(backoff * (attempt + 1))
    if last:
        raise last
    return {}

logger = logging.getLogger(__name__)

# 국민연금 신고자 문자열(실측: 항상 정확히 이 값). 표기 흔들림 대비 부분일치로 매칭.
NPS_FILER_KEYWORDS = ("국민연금",)

# 지분공시 상세유형(pblntf_detail_ty): D001 = 주식등의대량보유상황보고서(5%룰).
_DETAIL_LARGE_HOLDING = "D001"

# 현재 보유 현황으로 잡는 최소 지분율(5%룰 임계). 이 밑으로 떨어진 최신 보고는
# 사실상 '이탈'이므로 현재 보유 표에서는 제외하고 변동내역에서만 다룬다.
_MIN_HOLDING_RATE = 5.0

PriceFn = Callable[[str], float | None]


def _is_nps(name: str | None) -> bool:
    text = (name or "").strip()
    return any(keyword in text for keyword in NPS_FILER_KEYWORDS)


def _parse_num(value) -> float | None:
    if value is None:
        return None
    text = str(value).strip().replace(",", "")
    if not text or text in {"-", "--"}:
        return None
    try:
        return float(text)
    except ValueError:
        return None


def _norm_date(value: str | None) -> str:
    """'YYYY-MM-DD' / 'YYYYMMDD' 를 'YYYYMMDD' 로 정규화."""
    text = (value or "").strip().replace("-", "")
    return text[:8]


# corp_code 없이 list.json을 부를 때 DART가 허용하는 최대 검색기간(3개월). 안전하게
# 80일 단위로 청크. 이보다 넓은 lookback은 여러 청크로 쪼개 union한다(error 100 방지).
_SWEEP_CHUNK_DAYS = 80


def _sweep_nps_disclosures_chunked(
    bgn_de: str,
    end_de: str,
    *,
    detail_ty: str | None = None,
) -> list[dict]:
    """[bgn, end] 를 80일 이하 청크로 쪼개 국민연금 지분공시를 훑어 union.

    corp_code 없는 list.json은 검색기간 3개월 제한(error 100)이 있으므로 필수.
    """
    from datetime import datetime, timedelta

    start = datetime.strptime(bgn_de, "%Y%m%d")
    end = datetime.strptime(end_de, "%Y%m%d")
    seen_rcept: set[str] = set()
    rows: list[dict] = []
    cursor = start
    while cursor <= end:
        chunk_end = min(cursor + timedelta(days=_SWEEP_CHUNK_DAYS - 1), end)
        for item in _sweep_nps_disclosures(
            cursor.strftime("%Y%m%d"), chunk_end.strftime("%Y%m%d"), detail_ty=detail_ty
        ):
            rcept_no = item.get("rcept_no") or f"{item.get('corp_code')}-{item.get('rcept_dt')}"
            if rcept_no in seen_rcept:
                continue
            seen_rcept.add(rcept_no)
            rows.append(item)
        cursor = chunk_end + timedelta(days=1)
    return rows


def _sweep_nps_disclosures(
    bgn_de: str,
    end_de: str,
    *,
    detail_ty: str | None = None,
    max_pages: int = 120,
) -> list[dict]:
    """지분공시(D) 목록을 훑어 국민연금 신고건만 반환. corp_code 없이 날짜+유형으로 조회.

    검색기간은 3개월 이내여야 한다(넓은 구간은 _sweep_nps_disclosures_chunked 사용).
    """
    key = _api_key()
    if not key:
        return []

    def _fetch_page(page_no: int) -> dict:
        params = {
            "crtfc_key": key,
            "bgn_de": bgn_de,
            "end_de": end_de,
            "pblntf_ty": "D",
            "page_no": page_no,
            "page_count": 100,
        }
        if detail_ty:
            params["pblntf_detail_ty"] = detail_ty
        return _request_json_retry("list.json", params, allow_no_data=True, timeout_seconds=10)

    # 1페이지로 total_page 파악 후, 나머지 페이지는 병렬 조회(순차면 수백 페이지에
    # 수 분 걸림 — D001 전체 회사 공시가 30일당 ~31페이지).
    try:
        first = _fetch_page(1)
    except Exception as exc:  # noqa: BLE001
        logger.warning("NPS disclosure sweep failed (page 1): %s", exc)
        return []
    if first.get("status") not in {"000", None}:
        return []

    rows: list[dict] = [it for it in (first.get("list") or []) if _is_nps(it.get("flr_nm"))]
    total_page = min(int(first.get("total_page") or 1), max_pages)
    if total_page <= 1:
        return rows

    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
        futures = {pool.submit(_fetch_page, p): p for p in range(2, total_page + 1)}
        for future in concurrent.futures.as_completed(futures):
            try:
                payload = future.result()
            except Exception as exc:  # noqa: BLE001 - 일부 페이지 실패는 부분수집으로 진행
                logger.warning("NPS disclosure sweep page %s failed: %s", futures[future], exc)
                continue
            for item in payload.get("list") or []:
                if _is_nps(item.get("flr_nm")):
                    rows.append(item)
    return rows


def _nps_majorstock_rows(corp_code: str) -> list[dict]:
    """corp의 대량보유 상황보고 중 국민연금 보고분만 최신순 정렬해 반환."""
    key = _api_key()
    if not key:
        return []
    try:
        payload = _request_json_retry(
            "majorstock.json",
            {"crtfc_key": key, "corp_code": corp_code},
            allow_no_data=True,
            timeout_seconds=8,
        )
    except Exception as exc:  # noqa: BLE001
        logger.info("NPS majorstock fetch failed for %s: %s", corp_code, exc)
        return []
    rows = [r for r in (payload.get("list") or []) if _is_nps(r.get("repror"))]
    for row in rows:
        row.setdefault("rate_source", "majorstock")
    rows.sort(
        key=lambda r: (_norm_date(r.get("rcept_dt")), r.get("rcept_no") or ""),
        reverse=True,
    )
    return rows


def _list_json(params: dict) -> dict:
    """`list.json` 얇은 래퍼 — 원문 폴백이 쓰는 공시목록 조회."""
    key = _api_key()
    if not key:
        return {}
    try:
        return _request_json_retry(
            "list.json",
            {**params, "crtfc_key": key},
            allow_no_data=True,
            timeout_seconds=10,
        )
    except Exception as exc:  # noqa: BLE001
        logger.info("NPS list.json fetch failed (%s): %s", params.get("corp_code"), exc)
        return {}


def _nps_document_rows(
    corp_code: str,
    *,
    bgn_de: str,
    end_de: str,
    cache: dict | None,
    unresolved: list | None = None,
) -> list[dict]:
    """`majorstock.json` 이 국민연금 행을 못 준 corp 의 **원문 폴백**.

    majorstock 은 전체 이력이 아니라 최근 일부만 준다(kr_nps_report 모듈 docstring의
    실측 근거). 삼성전자처럼 다른 보고자가 자주 신고하는 종목은 국민연금 행이 응답
    창 밖으로 밀려나 종목 자체가 사라졌다. 접수번호로 신고서 원문을 읽어 되살린다.
    """
    return kr_nps_report.nps_rows_from_documents(
        corp_code,
        list_fn=_list_json,
        is_nps=_is_nps,
        bgn_de=bgn_de,
        end_de=end_de,
        cache=cache,
        unresolved=unresolved,
    )


def _action_from_delta(qty_delta: float | None, reason: str | None) -> str:
    reason_text = reason or ""
    if "신규" in reason_text:
        return "신규"
    if "보유목적" in reason_text or "목적 변경" in reason_text or "목적변경" in reason_text:
        return "목적변경"
    if qty_delta is None:
        return "변동"
    if qty_delta > 0:
        return "매수"
    if qty_delta < 0:
        return "매도"
    return "변동"


def _holding_from_rows(
    corp_code: str,
    corp_name: str,
    stock_code: str,
    rows: list[dict],
) -> dict | None:
    if not rows:
        return None
    latest = rows[0]
    stkrt = _parse_num(latest.get("stkrt"))
    stkqy = _parse_num(latest.get("stkqy"))
    return {
        "corp_code": corp_code,
        "code": stock_code,
        "name": corp_name or latest.get("corp_name") or stock_code,
        "stkrt": stkrt,
        "stkqy": stkqy,
        "stkrt_irds": _parse_num(latest.get("stkrt_irds")),
        "stkqy_irds": _parse_num(latest.get("stkqy_irds")),
        "last_report_date": _norm_date(latest.get("rcept_dt")),
        "report_reason": latest.get("report_resn") or "",
        "report_tp": latest.get("report_tp") or "",
        "rcept_no": latest.get("rcept_no") or "",
        # 수치 출처: majorstock 구조화 응답인지, 신고서 원문 파싱인지.
        # 화면이 "왜 이 종목이 이제 보이나"를 설명할 수 있어야 한다.
        "rate_source": latest.get("rate_source") or "majorstock",
        "history_count": len(rows),
        "history": [
            {
                "date": _norm_date(r.get("rcept_dt")),
                "stkrt": _parse_num(r.get("stkrt")),
                "stkqy": _parse_num(r.get("stkqy")),
                "stkrt_irds": _parse_num(r.get("stkrt_irds")),
                "stkqy_irds": _parse_num(r.get("stkqy_irds")),
                "reason": r.get("report_resn") or "",
                "rcept_no": r.get("rcept_no") or "",
            }
            for r in rows[:24]
        ],
    }


def discover_nps_universe(*, end_date: str, lookback_days: int) -> dict[str, list]:
    """[end-lookback, end] 창에서 국민연금 5%룰(D001) 신고 corp 유니버스를 발견.

    corp별 최신 대량보유 수치는 majorstock 에서 따로 읽으므로 여기선 corp 목록만
    모은다. 반환: {corp_code: [corp_name, stock_code]}. (JSON 영속 친화적 list 값)
    """
    from datetime import datetime, timedelta

    end_dt = datetime.strptime(end_date, "%Y%m%d")
    bgn_de = (end_dt - timedelta(days=max(30, lookback_days))).strftime("%Y%m%d")
    disclosures = _sweep_nps_disclosures_chunked(
        bgn_de, end_date, detail_ty=_DETAIL_LARGE_HOLDING
    )
    out: dict[str, list] = {}
    for item in disclosures:
        corp_code = item.get("corp_code")
        if corp_code:
            out[corp_code] = [item.get("corp_name") or "", item.get("stock_code") or ""]
    return out


def build_holdings_from_universe(
    universe: dict[str, list],
    *,
    end_date: str,
    lookback_days: int,
    price_fn: PriceFn | None = None,
    max_workers: int = 6,
    report_cache: dict | None = None,
) -> dict:
    """주어진 corp 유니버스에 대해 최신 대량보유 수치로 현재 5%+ 보유를 확정하고,
    price_fn 이 있으면 최신 종가로 5%+ 한정 근사 비중을 계산한다.

    수치 출처는 2단이다.

    1. `majorstock.json` — 구조화 응답이라 싸고 빠르지만 **최근 일부만** 준다.
    2. 신고서 **원문**(`kr_nps_report`) — 1이 국민연금 행을 못 준 corp 에만 쓴다.

    2단이 없던 시절, 유니버스 561종 중 300종이 1단에서 국민연금 행 0건으로 조용히
    탈락했고 그 안에 최대 보유종목 삼성전자가 있었다(2026-08-18 실측).
    """
    from datetime import datetime, timedelta

    end_dt = datetime.strptime(end_date, "%Y%m%d")
    bgn_de = (end_dt - timedelta(days=max(30, lookback_days))).strftime("%Y%m%d")

    holdings: list[dict] = []
    rows_by_corp: dict[str, list[dict]] = {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=max_workers) as pool:
        futures = {
            pool.submit(_nps_majorstock_rows, corp_code): corp_code
            for corp_code in universe
        }
        for future in concurrent.futures.as_completed(futures):
            corp_code = futures[future]
            try:
                rows_by_corp[corp_code] = future.result()
            except Exception:  # noqa: BLE001
                rows_by_corp[corp_code] = []

    # 2단 폴백 — majorstock 이 국민연금 행을 못 준 corp 만 원문으로 되살린다.
    missing = [corp_code for corp_code in universe if not rows_by_corp.get(corp_code)]
    recovered = 0
    unresolved: list[dict] = []
    if missing:
        lock = threading.Lock()
        with concurrent.futures.ThreadPoolExecutor(max_workers=max_workers) as pool:
            futures = {
                pool.submit(
                    _nps_document_rows,
                    corp_code,
                    bgn_de=bgn_de,
                    end_de=end_date,
                    cache=report_cache,
                    unresolved=unresolved,
                ): corp_code
                for corp_code in missing
            }
            for future in concurrent.futures.as_completed(futures):
                corp_code = futures[future]
                try:
                    rows = future.result()
                except Exception:  # noqa: BLE001
                    rows = []
                if rows:
                    with lock:
                        rows_by_corp[corp_code] = rows
                        recovered += 1
        # 재시도까지 하고도 못 읽은 신고. `latest` 는 그 corp 의 **최신** 신고를
        # 못 읽었다는 뜻이라, 현재 지분율 대신 한 단계 과거 수치가 실린 corp 수다.
        # 조용히 넘기면 빌드마다 종목 수가 흔들리는 이유를 아무도 모른다.
        stale_latest = sorted({u["corp_code"] for u in unresolved if u.get("latest")})
        if unresolved:
            logger.warning(
                "NPS document fallback unresolved: %s reports (%s corps served by an older report: %s)",
                len(unresolved), len(stale_latest), ", ".join(stale_latest[:12]),
            )
        logger.info(
            "NPS document fallback: %s corps missing from majorstock, %s recovered",
            len(missing), recovered,
        )

    for corp_code, meta in universe.items():
        corp_name = meta[0] if meta else ""
        stock_code = meta[1] if meta and len(meta) > 1 else ""
        holding = _holding_from_rows(
            corp_code, corp_name, stock_code, rows_by_corp.get(corp_code) or []
        )
        if holding and (holding["stkrt"] is None or holding["stkrt"] >= _MIN_HOLDING_RATE):
            holdings.append(holding)

    # 근사 시가평가 → 비중
    priced_count = 0
    total_market_value = 0.0
    if price_fn is not None:
        prepare = getattr(price_fn, "prepare", None)
        if callable(prepare):
            # 운영 price_fn은 여기서 전체 종목을 한 번에 LS Redis bulk 조회한다.
            # 개별 holding 루프가 외부 `/daily` 요청 루프로 변하지 않게 하는 경계다.
            prepare([holding.get("code") or "" for holding in holdings])
        for holding in holdings:
            price = price_fn(holding["code"]) if holding.get("code") else None
            if price and holding.get("stkqy"):
                mv = price * holding["stkqy"]
                holding["price"] = price
                holding["market_value"] = mv
                total_market_value += mv
                priced_count += 1
            else:
                holding["price"] = price
                holding["market_value"] = None
        if total_market_value > 0:
            for holding in holdings:
                mv = holding.get("market_value")
                holding["weight_pct"] = (
                    round(mv / total_market_value * 100, 4) if mv else None
                )

    # 비중 있으면 비중, 없으면 지분율 내림차순
    holdings.sort(
        key=lambda h: (
            h.get("weight_pct") if h.get("weight_pct") is not None else -1,
            h.get("stkrt") or 0,
        ),
        reverse=True,
    )

    return {
        "as_of_date": end_date,
        "lookback_days": lookback_days,
        "source": (
            "OpenDART 지분공시(주식등의대량보유상황보고서 · majorstock.json "
            "+ 미수록분은 신고서 원문 document.xml)"
        ),
        "coverage_note": (
            "DART 5% 대량보유 공시 기준. 5% 미만 보유분은 미공시라 누락 — "
            "비중은 5%+ 유니버스 한정 근사(보유주식수×최신종가). "
            "지분율·보유수는 각 종목의 최신 신고일 기준이라 그 이후 변동(신고의무 미달)은 반영되지 않는다."
        ),
        "total_holdings": len(holdings),
        "priced_count": priced_count,
        "document_recovered": recovered,
        "document_unresolved": len(unresolved),
        # 최신 신고를 못 읽어 한 단계 과거 수치로 실린 corp 수(0 이어야 정상).
        "document_stale_latest": len({u["corp_code"] for u in unresolved if u.get("latest")}),
        "total_market_value": total_market_value if total_market_value > 0 else None,
        "weight_basis": "priced_market_value" if priced_count else None,
        "holdings": holdings,
    }


def build_nps_holdings(
    *,
    lookback_days: int = 540,
    end_date: str,
    price_fn: PriceFn | None = None,
    max_workers: int = 6,
) -> dict:
    """발견(discover) + 확정(build)을 한 번에 하는 편의 래퍼. 유니버스 영속을 쓰는
    운영 경로는 nps_store 가 discover_nps_universe / build_holdings_from_universe 를
    직접 조합한다(재빌드마다 넓은 sweep을 반복하지 않도록)."""
    universe = discover_nps_universe(end_date=end_date, lookback_days=lookback_days)
    return build_holdings_from_universe(
        universe,
        end_date=end_date,
        lookback_days=lookback_days,
        price_fn=price_fn,
        max_workers=max_workers,
    )


def build_nps_daily_changes(target_date: str, *, max_workers: int = 6) -> dict:
    """target_date('YYYYMMDD')에 DART 접수된 국민연금 지분공시 변동내역을 만든다.

    NPS 실제 매매일이 아니라 '공시 접수일' 기준(공시는 며칠 지연될 수 있음)임을
    소비 계층에서 표기한다. 대량보유(약식/일반)와 임원·주요주주 보고 모두 훑되,
    수치 증감은 majorstock.json 이력에서 해당일 보고분으로 매칭한다.
    """
    disclosures = _sweep_nps_disclosures(target_date, target_date)
    corp_codes = {
        item.get("corp_code"): (item.get("corp_name") or "", item.get("stock_code") or "")
        for item in disclosures
        if item.get("corp_code")
    }
    # 해당일 접수번호 집합 — 대량보유(majorstock) 행을 접수번호로 정확 매칭.
    day_rcept_nos = {item.get("rcept_no") for item in disclosures if item.get("rcept_no")}

    changes: list[dict] = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=max_workers) as pool:
        futures = {
            pool.submit(_nps_majorstock_rows, corp_code): (corp_code, meta)
            for corp_code, meta in corp_codes.items()
        }
        for future in concurrent.futures.as_completed(futures):
            corp_code, (corp_name, stock_code) = futures[future]
            try:
                rows = future.result()
            except Exception:  # noqa: BLE001
                rows = []
            for row in rows:
                # 접수번호 우선 매칭, 없으면 접수일로 폴백.
                if row.get("rcept_no") not in day_rcept_nos and _norm_date(row.get("rcept_dt")) != target_date:
                    continue
                qty_delta = _parse_num(row.get("stkqy_irds"))
                reason = row.get("report_resn") or ""
                changes.append(
                    {
                        "corp_code": corp_code,
                        "code": stock_code,
                        "name": corp_name or row.get("corp_name") or stock_code,
                        "action": _action_from_delta(qty_delta, reason),
                        "stkrt": _parse_num(row.get("stkrt")),
                        "stkrt_irds": _parse_num(row.get("stkrt_irds")),
                        "stkqy": _parse_num(row.get("stkqy")),
                        "stkqy_irds": qty_delta,
                        "report_reason": reason,
                        "report_tp": row.get("report_tp") or "",
                        "report_date": target_date,
                        "rcept_no": row.get("rcept_no") or "",
                    }
                )

    changes.sort(key=lambda c: abs(c.get("stkrt_irds") or 0), reverse=True)
    counts = {"매수": 0, "매도": 0, "신규": 0, "목적변경": 0, "변동": 0}
    for change in changes:
        counts[change["action"]] = counts.get(change["action"], 0) + 1

    return {
        "session_date": target_date,
        "source": "OpenDART 지분공시(접수일 기준)",
        "note": "실제 매매일이 아니라 공시 접수일 기준. 대량보유 보고는 수일 지연될 수 있음.",
        "change_count": len(changes),
        "counts": counts,
        "changes": changes,
    }
