from __future__ import annotations

import concurrent.futures
import re
from datetime import datetime

import pandas as pd

from ._clock import kst_now
from .dart_fiscal_periods import REPORT_QUARTERS, period_end, resolve_fiscal_calendar
from .disclosure_ratios import ACCOUNTS, STOCK_KEYS
from .kr_official import (
    _api_key,
    _latest_statement_correction,
    _list_periodic_reports,
    _periodic_report_key,
    _request_json,
    _resolve_corp_meta_or_raise,
    _statement_receipt,
    _statement_rows,
    is_source_outage,
)

_REPORT_CODES = REPORT_QUARTERS  # 회계 분기 순서. 달력 날짜는 공시 입력으로 결정한다.

def _fetch_dart_period(corp_code: str, bsns_year: str, reprt_code: str) -> list[dict] | None:
    """보고서 1건의 행 목록. ``[]`` = DART 무자료(013), ``None`` = 조회 실패.

    둘을 섞으면 통신 오류로 빈 칸이 "보고서 없음"처럼 보인다.
    """
    key = _api_key()
    if not key:
        return None
    try:
        payload = _request_json(
            "fnlttSinglAcntAll.json",
            {
                "crtfc_key": key,
                "corp_code": corp_code,
                "bsns_year": bsns_year,
                "reprt_code": reprt_code,
                "fs_div": "CFS", # Consolidated
            },
            allow_no_data=True,
            timeout_seconds=10,
        )
        return _statement_rows(payload)
    except Exception as exc:
        if is_source_outage(exc):
            raise
        return None

# 같은 계정이 연도/보고서에 따라 표기만 바뀌는 알려진 변형(005930 실측).
# 누적 차감 체인이 계정명 기준이라, 정규화하지 않으면 경계 분기가 비거나
# 누적치가 분기 값으로 둔갑한다.
_ACCOUNT_ALIASES = {
    "수익(매출액)": "매출액",
    # 005930 2023 사업보고서처럼 최상단 매출 라인을 '영업수익'으로 싣는 보고서가 있다
    # (금융업권은 원래 '영업수익'이 매출 표기다). 같은 top-line 계정으로 취급한다.
    "영업수익": "매출액",
    # 키는 공백 제거 뒤 형태다(_normalize_account_name 이 먼저 공백을 없앤다).
    "영업활동으로인한현금흐름": "영업활동현금흐름",
    "투자활동으로인한현금흐름": "투자활동현금흐름",
    "재무활동으로인한현금흐름": "재무활동현금흐름",
}


def _normalize_account_name(acc: str) -> str:
    # 같은 계정이 보고서마다 띄어쓰기·'합계' 꼬리만 달리 실린다(009150 실측,
    # fnlttSinglAcntAll CFS): 2022·2023 1분기·2023 반기·2026 1분기·반기는 '자산 총계'·
    # '부채 총계'·'자본 총계', 2024 1분기 이후는 '유동자산 합계'·'유동부채 합계'. 이 표기만
    # 다른 행을 '자산총계'·'유동자산' 등과 같은 계정으로 맞추지 않으면 그 보고서의 재무상태표
    # 칸이 비어 부채비율·유동비율 추이가 끊긴다. 값은 원문 행 그대로이고 합성하지 않는다.
    acc = re.sub(r"\s+", "", acc)
    if acc.endswith("합계") and len(acc) > len("합계"):
        acc = acc[: -len("합계")]
    # '...(손실)' 접미는 흑자/적자 표기 차이일 뿐 같은 계정이다
    # (예: 2024년 1분기 '분기순이익(손실)' vs 반기 '반기순이익').
    if acc.endswith("(손실)"):
        acc = acc[: -len("(손실)")].strip()
    # '분기순이익'(1·3분기 보고서)/'반기순이익'(반기 보고서)은
    # 사업보고서의 '당기순이익'과 같은 계정이다.
    if "분기순이익" in acc:
        acc = acc.replace("분기순이익", "당기순이익")
    elif "반기순이익" in acc:
        acc = acc.replace("반기순이익", "당기순이익")
    return _ACCOUNT_ALIASES.get(acc, acc)


def _get_value(row: dict, key: str = "thstrm_amount") -> float | None:
    val = row.get(key)
    if not val:
        return None
    try:
        return float(val.replace(",", ""))
    except ValueError:
        return None

def _process_dart_records(records: list[dict]) -> dict[str, dict[str, float]]:
    # Returns {sj_nm: {account_nm: amount}} — 값은 모두 "누적 기준"으로 정규화한다.
    #
    # fnlttSinglAcntAll 필드 의미 (2024 사업연도 005930 실측):
    # - 손익계산서: 분/반기 보고서(11013/11012/11014)의 thstrm_amount 는 "당기 3개월"
    #   단독치이고, thstrm_add_amount 가 누적치다. 사업보고서(11011)는 thstrm_amount 가
    #   12개월 전체이며 thstrm_add_amount 는 빈 문자열이다.
    # - 현금흐름표: thstrm_amount 가 항상 누적치, thstrm_add_amount 는 None.
    # - 재무상태표: thstrm_amount 가 시점 스냅샷, thstrm_add_amount 는 None.
    # 따라서 thstrm_add_amount 우선 + thstrm_amount 폴백이면 세 계열 모두 누적 기준이
    # 되고, 이후 분기 단독치는 직전 누적 차감으로 일관되게 만들 수 있다.
    parsed = {"재무상태표": {}, "손익계산서": {}, "현금흐름표": {}}
    for row in records:
        sj = row.get("sj_nm", "")
        acc = _normalize_account_name(row.get("account_nm", "").strip())

        # OpenDART sometimes has '포괄손익계산서'
        if "손익" in sj:
            sj = "손익계산서"
        elif "재무상태" in sj:
            sj = "재무상태표"
        elif "현금흐름" in sj:
            sj = "현금흐름표"

        if sj in parsed and acc:
            val = _get_value(row, "thstrm_add_amount")
            if val is None:
                val = _get_value(row)
            if val is not None:
                parsed[sj][acc] = val
    return parsed

def _disclosure_observations(records: list[dict], year: str) -> dict[str, dict[str, dict]]:
    """같은 사업보고서의 당기·전기를 사용. 사업연도를 날짜로 바꾸지 않는다."""
    observations: dict[str, dict[str, dict]] = {year: {}}
    for key, (aliases, _) in ACCOUNTS.items():
        for alias in aliases:
            matches = []
            for row in records:
                if _normalize_account_name(row.get("account_nm", "").strip()) != alias:
                    continue
                section = row.get("sj_nm", "")
                if (key in STOCK_KEYS and "재무상태" not in section) or (key not in STOCK_KEYS and "손익" not in section):
                    continue
                if row.get("fs_div", "CFS") != "CFS" or row.get("account_detail", "-") not in ("", "-"):
                    continue
                if str(row.get("bsns_year", year)) != year or str(row.get("reprt_code", "11011")) != "11011":
                    continue
                context = {"start": None, "end": None, "currency": row.get("currency"), "source": "OpenDART", "basis": "연결", "accounting": "공시 원문 기준", "report_id": row.get("rcept_no"), "report_kind": "사업보고서", "period_kind": "annual"}
                current = {**context, "value": _get_value(row), "period_id": year, "business_year": int(year)}
                current["previous"] = {**context, "value": _get_value(row, "frmtrm_amount"), "period_id": str(int(year) - 1), "business_year": int(year) - 1}
                matches.append(current)
            if matches:
                if all(item == matches[0] for item in matches):
                    observations[year][key] = matches[0]
                break
    return observations


def get_kr_dart_dataframes(
    ticker: str, curr_date: str | None = None, *, fiscal_context: dict | None = None
) -> tuple[dict[str, pd.DataFrame], dict[str, pd.DataFrame], dict[str, dict[str, set[str]]]]:
    """(연간, 분기, 조회 실패 기간). 세 번째는 ``{"annual"|"quarterly": {제표: {"YYYY-MM-DD"}}}``
    — 그 기간 칸이 비면 무자료가 아니라 조회 실패다."""
    # 고유번호 매핑을 못 받으면 예외(조회 실패), DART 에 없는 종목이면 빈 결과(자료 없음).
    corp_meta = _resolve_corp_meta_or_raise(ticker)
    if not corp_meta:
        return {}, {}, {}
        
    corp_code = corp_meta["corp_code"]
    today = kst_now().date().isoformat()
    cutoff = curr_date or today
    base_year = datetime.strptime(cutoff, "%Y-%m-%d").year
    
    # 분기 20개(5개년)·반기 10개·연 5개를 채우려면 최근 보고서가 아직 미제출인
    # 연초(예: 3월 사업보고서 제출 전)에도 5개년치 분기가 나와야 하므로
    # base_year-6 부터 7개 사업연도를 돈다(종목당 최대 28회, 병렬 호출).
    # 미상장/미제출 연도는 DART 가 no-data 를 반환해 그대로 비워진다.
    years = [str(y) for y in range(base_year - 6, base_year + 1)]

    reports = _list_periodic_reports(corp_code, f"{years[0]}-01-01", today)
    by_receipt = {item["rcept_no"]: item for item in reports}
    filings_by_period: dict[tuple[str, str], list[dict]] = {}
    annual_months_by_year: dict[str, set[int]] = {}
    for item in reports:
        kind, end = _periodic_report_key(item)
        filings_by_period.setdefault((kind, end), []).append(item)
        if kind == "사업보고서":
            month = int(end[4:])
            business_year = str(int(end[:4]) - int(month != 12))
            annual_months_by_year.setdefault(business_year, set()).add(month)
    observed_months = {month for months in annual_months_by_year.values() for month in months}
    default_month = (fiscal_context or {}).get("fiscal_end_month")
    if not default_month and len(observed_months) == 1:
        default_month = next(iter(observed_months))
    calendar_by_year = {}
    for year in set(years) | annual_months_by_year.keys():
        months = annual_months_by_year.get(year, {default_month})
        if len(months) == 1:
            month = next(iter(months))
            if month:
                calendar_by_year[year] = {"fiscal_end_month": month, "year_offset": int(month != 12)}
    first_filed = {key: min(item["rcept_dt"] for item in filings) for key, filings in filings_by_period.items()}
    corrections = {key: _latest_statement_correction(filings) for key, filings in filings_by_period.items()}

    tasks = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as executor:
        for year in years:
            for code in _REPORT_CODES.keys():
                tasks.append(
                    (year, code, executor.submit(_fetch_dart_period, corp_code, year, code))
                )

    fetched = {}
    outages = set()
    for year, code, future in tasks:
        try:
            fetched[year, code] = future.result()
        except Exception as exc:
            if not is_source_outage(exc):
                raise
            outages.add((year, code))
            fetched[year, code] = None
    verified = {}
    unconfirmed = set()
    corrected = set()
    not_yet_filed = set()
    for (year, code), records in fetched.items():
        if not records:
            continue
        receipt = _statement_receipt(records)
        report = by_receipt.get(receipt)
        if report is None or any(
            str(row.get("bsns_year", year)) != year or str(row.get("reprt_code", code)) != code
            for row in records
        ):
            unconfirmed.add((year, code))
            continue
        kind, reported_end = _periodic_report_key(report)
        expected_kind = {"11011": "사업보고서", "11012": "반기보고서"}.get(code, "분기보고서")
        # Q1 and Q3 share a report title, so check the independently established end month.
        expected_end = period_end(year, code, calendar_by_year.get(year, {}))[:7].replace("-", "")
        latest_correction = corrections[kind, reported_end]
        if (
            kind != expected_kind or reported_end != expected_end
            or (latest_correction and receipt != latest_correction)
        ):
            unconfirmed.add((year, code))
            continue
        if first_filed[kind, reported_end] > cutoff.replace("-", ""):
            not_yet_filed.add(code)
            continue
        if "정정" in report["report_nm"].split(kind, 1)[0]:
            corrected.add(code)
        verified[year, code] = records

    fiscal = resolve_fiscal_calendar(fiscal_context, verified)
    mixed_year_ends = len(observed_months) > 1
    if mixed_year_ends:
        fiscal["mixed_year_ends"] = True
    period_labels = {
        (year, code): period_end(year, code, calendar_by_year.get(year, {}) if mixed_year_ends else fiscal)
        for year, code in fetched
    }
    ratio_observations = {}
    results_by_period = {}
    failed_reports = set()
    other_failures = set()
    for key, records in fetched.items():
        year, code = key
        if records is None or key in unconfirmed:
            failed_reports.add(key)
            if records is None and key not in outages:
                other_failures.add(code)
        elif key in verified:
            if code == "11011":
                observations = _disclosure_observations(records, year)[year]
                previous_year = str(int(year) - 1)
                if mixed_year_ends:
                    prior_calendar = calendar_by_year.get(previous_year) if previous_year in annual_months_by_year else None
                    for observation in observations.values():
                        observation["end"] = period_labels[key]
                        if prior_calendar:
                            observation["previous"]["end"] = period_end(previous_year, "11011", prior_calendar)
                elif fiscal.get("year_offset") is not None:
                    for observation in observations.values():
                        observation["end"] = period_labels[key]
                        observation["previous"]["end"] = period_end(previous_year, "11011", fiscal)
                ratio_observations[year] = observations
            results_by_period[key] = _process_dart_records(records)

    # The next standalone flow also fails when its preceding cumulative report failed.
    flow_failed = set(failed_reports)
    for year in years:
        for prev_code, curr_code in (("11013", "11012"), ("11012", "11014"), ("11014", "11011")):
            previous, current = (year, prev_code), (year, curr_code)
            if previous in failed_reports and current in results_by_period:
                flow_failed.add(current)
    annual_failed = {period_labels[key] for key in failed_reports if key[1] == "11011"}
    failed_periods = {
        "annual": {kind: set(annual_failed) for kind in ("income", "balance", "cashflow")},
        "quarterly": {
            "income": {period_labels[key] for key in flow_failed},
            "balance": {period_labels[key] for key in failed_reports},
            "cashflow": {period_labels[key] for key in flow_failed},
        },
    }

    # Now we must isolate quarterly data for Income Statement and Cash Flow
    # Balance sheet is snapshot, so Q2 = Q2.
    # Income/Cashflow Q2 = H1 - Q1, Q3 = 9M - H1, Q4 = Annual - 9M
    
    annual_data = {"income": {}, "balance": {}, "cashflow": {}}
    quarterly_data = {"income": {}, "balance": {}, "cashflow": {}}
    
    for year in years:
        q1 = results_by_period.get((year, "11013"))
        q2_cum = results_by_period.get((year, "11012"))
        q3_cum = results_by_period.get((year, "11014"))
        q4_cum = results_by_period.get((year, "11011")) # Annual
        
        if q4_cum:
            for key, sj in [("income", "손익계산서"), ("balance", "재무상태표"), ("cashflow", "현금흐름표")]:
                annual_data[key][period_labels[year, "11011"]] = q4_cum[sj]

        # Isolate quarters
        for code, curr, prev in [
            ("11013", q1, None),
            ("11012", q2_cum, q1),
            ("11014", q3_cum, q2_cum),
            ("11011", q4_cum, q3_cum),
        ]:
            if not curr:
                continue
            period_label = period_labels[year, code]
            
            # Balance sheet: take as is
            quarterly_data["balance"][period_label] = curr["재무상태표"]

            # Income/Cashflow: 누적치이므로 직전 보고서 누적을 차감해 분기 단독치를 만든다.
            # 1분기는 누적 == 단독이라 그대로 쓴다. 2~4분기에서 직전 누적에 같은 계정이
            # 없으면 차감이 불가능한데, 이때 누적치를 그대로 분기 값으로 넣으면
            # 반기·9개월·연간 누적이 분기로 둔갑하는 오염이 생기므로 비워 둔다.
            for key, sj in [("income", "손익계산서"), ("cashflow", "현금흐름표")]:
                if code == "11013":
                    quarterly_data[key][period_label] = dict(curr[sj])
                    continue
                isolated = {}
                for acc, val in curr[sj].items():
                    if prev and sj in prev and acc in prev[sj]:
                        isolated[acc] = val - prev[sj][acc]
                quarterly_data[key][period_label] = isolated

    # Convert to DataFrames
    annual_sets = {
        k: pd.DataFrame(v).fillna(value=pd.NA) for k, v in annual_data.items() if v
    }
    quarterly_sets = {
        k: pd.DataFrame(v).fillna(value=pd.NA) for k, v in quarterly_data.items() if v
    }
    
    annual_sets.setdefault("income", pd.DataFrame()).attrs["disclosure_observations"] = ratio_observations
    quarterly_sets.setdefault("income", pd.DataFrame())
    for frame in [*annual_sets.values(), *quarterly_sets.values()]:
        frame.attrs["fiscal_calendar"] = fiscal
    if mixed_year_ends:
        fiscal_quarters = {
            period_labels[year, code]: (int(year), _REPORT_CODES[code])
            for year, code in [*sorted(failed_reports), *verified]
        }
        for frame in quarterly_sets.values():
            frame.attrs["fiscal_quarters"] = fiscal_quarters
    unconfirmed_codes = {code for _, code in unconfirmed}
    for granularity, datasets in (("annual", annual_sets), ("quarterly", quarterly_sets)):
        codes = {"11011"} if granularity == "annual" else set(_REPORT_CODES)
        diagnostics = datasets["income"].attrs
        diagnostics["outage"] = any(code in codes for _, code in outages) and not (
            codes & (unconfirmed_codes | other_failures)
        )
        diagnostics["unconfirmed"] = bool(codes & unconfirmed_codes)
        diagnostics["corrected"] = bool(codes & corrected)
        diagnostics["not_yet_filed"] = bool(codes & not_yet_filed)
    return annual_sets, quarterly_sets, failed_periods
