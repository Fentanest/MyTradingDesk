from datetime import datetime

import pandas as pd
import pytest
import requests

from service.providers.adapters import kr_official, us_sec
from service.providers.adapters import statement_history as history
from service.providers.adapters import statement_history_kr_dart as dart
from service.providers.adapters import statement_history_us_sec as sec

_REQUEST_DART_JSON = kr_official._request_json
TODAY = "2026-12-03"
ORIGINAL = {"report_nm": "분기보고서 (2024.09)", "rcept_dt": "20241114", "rcept_no": "first"}
CORRECTION = {"report_nm": "[기재정정]분기보고서 (2024.09)", "rcept_dt": "20250510", "rcept_no": "fix"}
PRIOR_ANNUAL = {"report_nm": "사업보고서 (2023.12)", "rcept_dt": "20240320", "rcept_no": "prior"}
LATE_ANNUAL = {"report_nm": "사업보고서 (2025.12)", "rcept_dt": "20260320", "rcept_no": "late"}


def _row(receipt):
    return {"rcept_no": receipt, "sj_nm": "재무상태표", "account_nm": "자산총계", "thstrm_amount": "9000000"}


def _clock_and_yahoo(monkeypatch):
    clock = lambda: datetime.fromisoformat(TODAY)
    for module, name in ((history, "kst_now"), (history, "et_now"), (dart, "kst_now"), (sec, "et_now"), (kr_official, "kst_naive_now")):
        monkeypatch.setattr(module, name, clock)
    calls = []
    revenue = pd.DataFrame({"2025-12-31": {"Total Revenue": 7_000_000}})

    class Yahoo:
        income_stmt = quarterly_income_stmt = revenue
        balance_sheet = cashflow = quarterly_balance_sheet = quarterly_cashflow = pd.DataFrame()

    def ticker(symbol):
        calls.append(symbol)
        return Yahoo()

    monkeypatch.setattr(history.yf, "Ticker", ticker)
    monkeypatch.setattr(history, "yf_retry", lambda fn: fn())
    return calls


def _dart(monkeypatch, reports, rows, *, page_error=None, report_key=("2024", "11014"), statement_payload=None):
    monkeypatch.setattr(kr_official, "_api_key", lambda: "dummy")
    monkeypatch.setattr(dart, "_api_key", lambda: "dummy")
    resolve = lambda _: {"corp_code": "fixture"}
    monkeypatch.setattr(dart, "_resolve_corp_meta_or_raise", resolve)
    monkeypatch.setattr(kr_official, "_resolve_corp_meta", resolve)
    monkeypatch.setattr(kr_official, "_cached_fiscal_end_month", lambda _: 12)

    def respond(endpoint, params, **kwargs):
        if endpoint == "list.json":
            assert (params["last_reprt_at"], params["pblntf_ty"]) == ("N", "A")
            page = params["page_no"]
            if page == 1 and page_error == "missing_pagination":
                return {"status": "000", "list": reports[:1]}
            if page == 2 and page_error == "connection":
                raise requests.ConnectionError()
            if page == 2 and page_error == "no_data":
                return {"status": "013", "list": None}
            return {"status": "000", "page_no": page, "total_page": len(reports),
                    "total_count": len(reports), "list": [reports[page - 1]]}
        assert endpoint == "fnlttSinglAcntAll.json"
        key = params["bsns_year"], params["reprt_code"]
        if isinstance(rows, dict) and key in rows:
            return {"status": "000", "list": rows[key]}
        if not isinstance(rows, dict) and key == report_key:
            return statement_payload if statement_payload is not None else {"status": "000", "list": rows}
        return {"status": "013"}

    monkeypatch.setattr(kr_official, "_request_json", respond)
    monkeypatch.setattr(dart, "_request_json", respond)
    kr_official._find_latest_periodic_report_cached_raw.cache_clear()


def _sec(monkeypatch, *facts):
    monkeypatch.setattr(sec, "_resolve_company_meta", lambda _, **kw: {"cik": "1"})
    monkeypatch.setattr(sec, "_finnhub_get", lambda *_: {})
    payload = {"facts": {"us-gaap": {
        "Revenues": {"units": {"USD": list(facts)}},
    }}}
    monkeypatch.setattr(sec, "_request_companyfacts", lambda _: payload)


def _history(ticker, market, cutoff):
    return history.build_statement_history_groups(ticker, market=market, curr_date=cutoff)


@pytest.mark.parametrize("market", ["kr", "us"])
def test_report_ending_before_cutoff_but_first_filed_after_is_excluded(monkeypatch, market):
    yahoo = _clock_and_yahoo(monkeypatch)
    if market == "kr":
        ticker = "005930.KS"
        _dart(monkeypatch, [LATE_ANNUAL], [_row("late")], report_key=("2025", "11011"))
        assert kr_official.get_financial_statement_details_dart(ticker, "2026-01-15").startswith("<no OpenDART")
    else:
        ticker = "TEST"
        _sec(monkeypatch, dict(start="2025-01-01", end="2025-12-31", filed="2026-03-20", form="10-K", val=9_000_000))
    for cutoff in ("2026-01-15", "2026-03-19"):
        groups = _history(ticker, market, cutoff)
        assert [group["reason"] for group in groups] == ["not_yet_filed"]
    assert any(group["granularity"] == "annual" for group in _history(ticker, market, "2026-03-20"))
    assert yahoo == []


@pytest.mark.parametrize("market,form,frame", [
    ("kr", None, None), ("us", "10-Q/A", "CY2024Q3"), ("us", "10-Q", None),
])
def test_period_already_filed_uses_latest_correction_and_live_badge(monkeypatch, market, form, frame):
    yahoo = _clock_and_yahoo(monkeypatch)
    if market == "kr":
        ticker, group_id = "005930.KS", "balance_quarterly"
        _dart(monkeypatch, [CORRECTION, ORIGINAL, PRIOR_ANNUAL], [_row("fix")])
        past_details = kr_official.get_financial_statement_details_dart(ticker, "2025-01-15")
        assert "자산총계 = 9000000 KRW" in past_details and "- Values receipt no: fix" in past_details
        assert "정정 공시 반영" in kr_official.get_financial_statement_details_dart(ticker, TODAY)
    else:
        ticker, group_id = "TEST", "income_quarterly"
        period = dict(start="2024-07-01", end="2024-09-30")
        _sec(monkeypatch,
             {**period, "filed": "2024-11-14", "form": "10-Q", "val": 2_000_000},
             {**period, "filed": "2025-05-10", "form": form, "val": 9_000_000, "frame": frame})
    for cutoff in ("2025-01-15", TODAY):
        group = next(group for group in _history(ticker, market, cutoff) if group["id"] == group_id)
        assert any(row["values"] == [9.0] for row in group["rows"])
        badge = group["source_diagnostics"].get("source_badge")
        assert badge == ("정정 공시 반영" if cutoff == TODAY else None)
    assert yahoo == []


@pytest.mark.parametrize("damage", ["missing_receipt", "mixed_receipts", "broken_page"])
def test_dart_corruption_is_blocked_in_both_read_paths(monkeypatch, damage):
    yahoo = _clock_and_yahoo(monkeypatch)
    ticker = "005930.KS"
    rows = [_row("fix")]
    if damage == "missing_receipt":
        rows += [_row(None)]
    elif damage == "mixed_receipts":
        rows += [_row("first")]
    page_error = "no_data" if damage == "broken_page" else None
    _dart(monkeypatch, [CORRECTION, ORIGINAL, PRIOR_ANNUAL], rows, page_error=page_error)
    groups = _history(ticker, "kr", "2025-01-15")
    assert [group["status"] for group in groups] == ["failed"]
    assert groups[0]["reason"] == ("incomplete_filing_list" if damage == "broken_page" else "unconfirmed")
    rendered = kr_official.get_financial_statement_details_dart(ticker, "2025-01-15")
    assert rendered.startswith("<OpenDART financial statements")
    assert "9000000" not in rendered
    assert yahoo == []


@pytest.mark.parametrize("market,ticker", [("kr", "005930.KS"), ("us", "TEST")])
@pytest.mark.parametrize("failure", [503, 403, "connection"])
def test_yahoo_requires_live_official_outage(monkeypatch, market, ticker, failure):
    yahoo = _clock_and_yahoo(monkeypatch)

    def fail(*args, **kwargs):
        if failure == "connection":
            raise requests.ConnectionError()
        response = requests.Response()
        response.status_code = failure
        if market == "kr":
            return response  # Exercise OpenDART's redacted HTTP error conversion.
        response.raise_for_status()

    if market == "kr":
        _dart(monkeypatch, [LATE_ANNUAL], [_row("late")], report_key=("2025", "11011"))
        monkeypatch.setattr(kr_official, "_request_json", _REQUEST_DART_JSON)
        monkeypatch.setattr(kr_official.requests, "get", fail)
    else:
        _sec(monkeypatch)
        monkeypatch.setattr(sec, "_request_companyfacts", fail)

    assert _history(ticker, market, "2025-01-15")[0]["reason"] == "fetch_failure"
    assert yahoo == []
    for cutoff in (None, TODAY):
        groups = _history(ticker, market, cutoff)
        if failure == 403:
            assert groups[0]["reason"] == "fetch_failure"
            assert yahoo == []
        else:
            income = next(group for group in groups if group["id"] == "income_annual")
            assert income["rows"][0]["values"] == [7.0]
            assert income["source_diagnostics"]["source_badge"] == "비공식 출처(Yahoo)"
    assert yahoo == ([] if failure == 403 else [ticker, ticker])

@pytest.mark.parametrize("form", ["10-K", "20-F", "40-F"])
def test_sec_annual_amendments_use_period_eligibility_across_metrics(monkeypatch, form):
    yahoo = _clock_and_yahoo(monkeypatch)
    period = dict(start="2024-01-01", end="2024-12-31")
    _sec(monkeypatch, {**period, "filed": "2025-05-10", "form": form + "/A", "val": 9_000_000})
    read_payload = sec._request_companyfacts

    def payload(cik):
        facts = read_payload(cik)["facts"]["us-gaap"]
        facts["Assets"] = {"units": {"USD": [
            {"end": period["end"], "filed": "2025-03-10", "form": form, "val": 99_000_000},
        ]}}
        return {"facts": {"us-gaap": facts}}

    monkeypatch.setattr(sec, "_request_companyfacts", payload)
    income = next(group for group in _history("TEST", "us", "2025-03-10") if group["id"] == "income_annual")
    assert income["rows"][0]["values"] == [9.0]
    assert yahoo == []


@pytest.mark.parametrize("page_error", ["missing_pagination", "connection"])
def test_incomplete_dart_list_stays_a_failure_even_live(monkeypatch, page_error):
    yahoo = _clock_and_yahoo(monkeypatch)
    ticker = "005930.KS"
    _dart(monkeypatch, [ORIGINAL, CORRECTION], [_row("first")], page_error=page_error)
    for cutoff in ("2025-01-15", TODAY):
        groups = _history(ticker, "kr", cutoff)
        assert [group["reason"] for group in groups] == ["incomplete_filing_list"]
        details = kr_official.get_financial_statement_details_dart(ticker, cutoff)
        assert "OpenDartIncompleteReportList" in details
    assert yahoo == []


@pytest.mark.parametrize("stale_receipt", ["first", "intermediate"])
def test_confirmed_dart_correction_disallows_stale_statement_receipts(monkeypatch, stale_receipt):
    yahoo = _clock_and_yahoo(monkeypatch)
    middle = {**CORRECTION, "rcept_dt": "20250401", "rcept_no": "intermediate"}
    ticker = "005930.KS"
    _dart(monkeypatch, [ORIGINAL, middle, CORRECTION, PRIOR_ANNUAL], [_row(stale_receipt)])
    for cutoff in ("2025-01-15", TODAY):
        assert [group["reason"] for group in _history(ticker, "kr", cutoff)] == ["unconfirmed"]
        details = kr_official.get_financial_statement_details_dart(ticker, cutoff)
        assert details.startswith("<OpenDART financial statements unconfirmed")
    assert yahoo == []


@pytest.mark.parametrize("code,include_annual", [("11013", True), ("11014", False), ("11014", True)])
def test_dart_binds_march_year_end_quarter_to_list_dates_without_context(monkeypatch, code, include_annual):
    yahoo = _clock_and_yahoo(monkeypatch)
    quarter = {**ORIGINAL, "report_nm": "분기보고서 (2024.12)", "rcept_dt": "20250210"}
    year_end = {**LATE_ANNUAL, "report_nm": "사업보고서 (2025.03)", "rcept_dt": "20250630"}
    reports = [quarter, year_end] if include_annual else [quarter]
    _dart(monkeypatch, reports, [_row("first")], report_key=("2024", code))
    groups = _history("005930.KS", "kr", "2025-02-11")
    if code == "11014" and include_annual:
        balance = next(group for group in groups if group["id"] == "balance_quarterly")
        assert balance["periods"] == ["사업연도 2024 Q3"]
        assert any(row["values"] == [9] for row in balance["rows"])
    else:
        assert [group["reason"] for group in groups] == ["unconfirmed"]
    assert yahoo == []


@pytest.mark.parametrize("payload", [
    {"status": "013"}, {"status": "000"}, {"status": "000", "list": {"rcept_no": "late"}},
])
def test_dart_statement_payload_distinguishes_no_data_from_damage(monkeypatch, payload):
    yahoo = _clock_and_yahoo(monkeypatch)
    ticker = "005930.KS"
    _dart(monkeypatch, [LATE_ANNUAL], [], report_key=("2025", "11011"), statement_payload=payload)
    groups = _history(ticker, "kr", TODAY)
    details = kr_official.get_financial_statement_details_dart(ticker, TODAY)
    if payload["status"] == "013":
        assert groups == []
        assert details.startswith("<no OpenDART financial statement rows")
    else:
        assert [group["reason"] for group in groups] == ["fetch_failure"]
        assert details.startswith("<OpenDART financial statements unavailable")
    assert yahoo == []


@pytest.mark.parametrize("error", ["503", "connection"])
def test_sec_ticker_map_outage_is_not_an_unregistered_symbol(monkeypatch, tmp_path, error):
    yahoo = _clock_and_yahoo(monkeypatch)
    monkeypatch.setattr(us_sec, "_cache_path", lambda: tmp_path / "ticker-map.json")

    def fail(_url):
        if error == "connection":
            raise requests.ConnectionError()
        response = requests.Response()
        response.status_code = 503
        response.raise_for_status()

    monkeypatch.setattr(us_sec, "_request_json", fail)
    assert us_sec._resolve_company_meta("TEST") is None  # Existing caller contract.
    assert [group["reason"] for group in _history("TEST", "us", "2025-01-15")] == ["fetch_failure"]
    assert yahoo == []
    income = next(group for group in _history("TEST", "us", TODAY) if group["id"] == "income_annual")
    assert income["source_diagnostics"]["source_badge"] == "비공식 출처(Yahoo)"
    assert yahoo == ["TEST"]

    monkeypatch.setattr(us_sec, "_SEC_TICKER_MAP_MIN_ENTRIES", 1)
    monkeypatch.setattr(us_sec, "_request_json", lambda _: {
        "fields": ["cik", "name", "ticker", "exchange"], "data": [[1, "Other", "OTHER", "Nasdaq"]],
    })
    assert _history("TEST", "us", TODAY) == []
    # A valid cached map also distinguishes an unregistered ticker during an outage.
    monkeypatch.setattr(us_sec, "_request_json", fail)
    monkeypatch.setattr(us_sec, "_is_cache_stale", lambda *_: True)
    assert _history("TEST", "us", TODAY) == []
    assert yahoo == ["TEST"]


@pytest.mark.parametrize("title", [None, " \t ", "투자설명서"])
def test_dart_list_requires_report_title_before_filtering(monkeypatch, title):
    yahoo = _clock_and_yahoo(monkeypatch)
    ticker = "005930.KS"
    report = {key: value for key, value in CORRECTION.items() if key != "report_nm"}
    if title is not None:
        report["report_nm"] = title
    _dart(monkeypatch, [ORIGINAL, report, PRIOR_ANNUAL], [_row("first")])
    for cutoff in ("2025-01-15", TODAY):
        groups = _history(ticker, "kr", cutoff)
        details = kr_official.get_financial_statement_details_dart(ticker, cutoff)
        if title and title.strip():
            assert "자산총계 = 9000000 KRW" in details
            balance = next(group for group in groups if group["id"] == "balance_quarterly")
            assert any(row["values"] == [9] for row in balance["rows"])
        else:
            assert [group["reason"] for group in groups] == ["incomplete_filing_list"]
            assert "OpenDartIncompleteReportList" in details and "9000000" not in details
    assert yahoo == []


def test_dart_mixed_fiscal_calendars_keep_verified_statement_and_ratio_dates(monkeypatch):
    yahoo = _clock_and_yahoo(monkeypatch)
    reports = [
        {"report_nm": "분기보고서 (2022.09)", "rcept_dt": "20221114", "rcept_no": "old-q3"},
        {"report_nm": "사업보고서 (2022.12)", "rcept_dt": "20230320", "rcept_no": "old"},
        {"report_nm": "사업보고서 (2023.12)", "rcept_dt": "20240320", "rcept_no": "previous"},
        {"report_nm": "분기보고서 (2024.12)", "rcept_dt": "20250210", "rcept_no": "new-q3"},
        {"report_nm": "사업보고서 (2025.03)", "rcept_dt": "20250630", "rcept_no": "new"},
    ]
    _dart(monkeypatch, reports, {
        ("2022", "11014"): [{**_row("old-q3"), "thstrm_amount": "7000000", "currency": "KRW"}],
        ("2022", "11011"): [{**_row("old"), "thstrm_amount": "8000000", "currency": "KRW"}],
        ("2024", "11014"): [{**_row("new-q3"), "thstrm_amount": "6000000", "currency": "KRW"}],
        ("2024", "11011"): [{**_row("new"), "currency": "KRW", "frmtrm_amount": "8500000"}],
    })
    context = {"fiscal_end_month": 3, "reports": {"new": {"year": 2025, "month": 3, "name": "사업보고서"}}}
    cutoff = "2025-07-01"
    groups = history.build_statement_history_groups("005930.KS", curr_date=cutoff, fiscal_context=context)
    by_id = {group["id"]: group for group in groups}
    for key in ("balance_annual", "balance_semiannual"):
        assert by_id[key]["periods"] == ["2022-12-31", "2025-03-31"]
        assert any(row["values"] == [8, 9] for row in by_id[key]["rows"])
    assert by_id["balance_quarterly"]["periods"] == ["2022-09-30", "2022-12-31", "2024-12-31", "2025-03-31"]
    annual, _, _ = dart.get_kr_dart_dataframes("005930.KS", cutoff, fiscal_context=context)
    raw = annual["income"].attrs["disclosure_observations"]
    assert raw["2022"]["assets"]["end"] == "2022-12-31"
    assert raw["2024"]["assets"]["previous"]["end"] == "2023-12-31"
    disclosure = by_id["disclosure_ratios_annual"]
    assert disclosure["periods"] == ["2024"]
    assert disclosure["ratio_basis"]["period_end"] == "2025-03-31"
    assert yahoo == []


@pytest.mark.parametrize("original_variant", ["eligible", "dimensioned", "quarter_form", "short_period"])
def test_sec_first_filing_can_be_proven_by_an_undisplayed_fact(monkeypatch, original_variant):
    yahoo = _clock_and_yahoo(monkeypatch)
    common = {"start": "2024-01-01", "end": "2024-12-31"}
    _sec(monkeypatch, {**common, "filed": "2025-05-10", "form": "10-K/A", "accn": "B", "val": 120_000_000})
    read_payload = sec._request_companyfacts
    original = {**common, "filed": "2025-03-12", "form": "10-K", "accn": "A", "val": 50_000_000}
    if original_variant == "dimensioned":
        original["segment"] = {"dimension": "segment"}
    elif original_variant == "quarter_form":
        original["form"] = "10-Q"
    elif original_variant == "short_period":
        original["start"] = "2024-10-01"

    def read_with_filing_evidence(cik):
        payload = read_payload(cik)
        payload["facts"]["us-gaap"]["AdvertisingExpense"] = {"units": {"USD": [original]}}
        return payload

    monkeypatch.setattr(sec, "_request_companyfacts", read_with_filing_evidence)
    cutoff = "2025-03-20"
    groups = _history("TEST", "us", cutoff)
    if original_variant == "eligible":
        income = next(group for group in groups if group["id"] == "income_annual")
        assert any(row["values"] == [120] for row in income["rows"])
        annual, _ = sec.get_us_sec_dataframes("TEST", cutoff)
        raw = annual["income"].attrs["disclosure_observations"]["2024-12-31"]
        assert raw["revenue"]["report_id"] == "B" and raw["revenue"]["value"] == 120_000_000
    else:
        assert [group["reason"] for group in groups] == ["not_yet_filed"]
    assert yahoo == []


# 10-K cover-page dei facts are instants at non-fiscal-year-end dates.
def _sec_payload_with_public_float(monkeypatch):
    monkeypatch.setattr(sec, "_resolve_company_meta", lambda _, **kw: {"cik": "1"})
    monkeypatch.setattr(sec, "_finnhub_get", lambda *_: {})
    def dur(start, end, filed, form, accn, val):
        return {"start": start, "end": end, "filed": filed, "form": form, "accn": accn, "val": val}
    def inst(end, filed, form, accn, val):
        return {"end": end, "filed": filed, "form": form, "accn": accn, "val": val}
    payload = {"facts": {
        "dei": {"EntityPublicFloat": {"units": {"USD": [
            inst("2023-06-30", "2024-02-20", "10-K", "K23", 5_000_000_000)]}}},
        "us-gaap": {
            "Revenues": {"units": {"USD": [
                dur("2022-01-01", "2022-12-31", "2023-02-20", "10-K", "K22", 900),
                dur("2023-01-01", "2023-12-31", "2024-02-20", "10-K", "K23", 1000)]}},
            "StockholdersEquity": {"units": {"USD": [
                inst("2022-12-31", "2023-02-20", "10-K", "K22", 400),
                inst("2023-06-30", "2023-08-05", "10-Q", "Q223", 450),
                inst("2023-12-31", "2024-02-20", "10-K", "K23", 500),
                inst("2023-06-30", "2024-08-05", "10-Q", "Q224", 450),
            ]}},
        },
    }}
    monkeypatch.setattr(sec, "_request_companyfacts", lambda _: payload)


@pytest.mark.parametrize("cutoff", ["2023-09-01", "2024-09-01"])
def test_sec_cover_page_instant_does_not_create_annual_period(monkeypatch, cutoff):
    yahoo = _clock_and_yahoo(monkeypatch)
    _sec_payload_with_public_float(monkeypatch)
    groups = _history("TEST", "us", cutoff)
    annual, _ = sec.get_us_sec_dataframes("TEST", cutoff)
    assert "not_yet_filed" not in [g.get("reason") for g in groups]
    periods = {g["id"]: g.get("periods") for g in groups}
    assert "2023-06-30" not in str(periods)
    assert yahoo == []
    if cutoff == "2024-09-01":
        assert periods["balance_annual"] == ["2022", "2023"]
        assert any(g["id"] == "growth_annual" for g in groups)


# Regression: undimensioned us-gaap instant at a quarter-end date inside a 10-K
# (e.g. single acquisition closing on 2023-06-30), no dei facts.
@pytest.mark.parametrize("cutoff", ["2023-09-01", "2024-09-01"])
def test_sec_usgaap_event_instant_does_not_create_annual_period(monkeypatch, cutoff):
    _clock_and_yahoo(monkeypatch)
    _sec_payload_with_public_float(monkeypatch)
    payload = sec._request_companyfacts("1")
    payload["facts"].pop("dei")
    payload["facts"]["us-gaap"]["BusinessCombinationRecognizedIdentifiableAssetsAcquiredAndLiabilitiesAssumedNet"] = {
        "units": {"USD": [{"end": "2023-06-30", "filed": "2024-02-20", "form": "10-K", "accn": "K23", "val": 77}]}}
    groups = _history("TEST", "us", cutoff)
    periods = {g["id"]: g.get("periods") for g in groups}
    assert "not_yet_filed" not in [g.get("reason") for g in groups]
    assert "2023-06-30" not in str(periods)
    if cutoff == "2024-09-01":
        assert periods["balance_annual"] == ["2022", "2023"]
        assert any(g["id"] == "growth_annual" for g in groups)
