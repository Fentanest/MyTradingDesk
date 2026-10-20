"""OpenDART 공시 목록·임원/대량보유 조회 — 명세 인자와 분석일 기준 (SW-P18-F4).

- list.json 명세 요청 인자에 stock_code 는 없고 회사 지정은 corp_code 다.
- elestock.json·majorstock.json 명세 요청 인자는 crtfc_key·corp_code 뿐이다. 서버는 기간을
  거르지 않고 오래된 순으로 준다(005930 실측: 분석일 세 개 모두 같은 2024-10-22~ 12건).
"""

from __future__ import annotations

from service.providers.adapters import kr_official


def _patch(monkeypatch, responses: dict[str, list[dict]]) -> dict[str, dict]:
    monkeypatch.setenv("OPENDART_API_KEY", "dummy")
    monkeypatch.setattr(kr_official, "_resolve_corp_meta", lambda *_a, **_k: {"corp_code": "00126380"})
    seen: dict[str, dict] = {}

    def _fake(endpoint, params, **_k):
        seen[endpoint] = dict(params)
        return {"status": "000", "list": responses.get(endpoint, [])}

    monkeypatch.setattr(kr_official, "_request_json", _fake)
    return seen


def test_disclosure_list_uses_corp_code_and_same_window(monkeypatch):
    seen = _patch(
        monkeypatch,
        {"list.json": [{"corp_name": "삼성전자", "report_nm": "주식등의대량보유상황보고서(일반)", "rcept_dt": "20261016", "flr_nm": "삼성물산", "rcept_no": "20261016000505"}]},
    )
    rendered = kr_official.get_recent_disclosures_dart("005930.KS", "2026-10-13", "2026-10-20")

    params = seen["list.json"]
    assert params["corp_code"] == "00126380"  # 반례: 종전 stock_code=005930, corp_code 없음
    assert "stock_code" not in params
    assert (params["bgn_de"], params["end_de"]) == ("20261013", "20261020")  # 대조: 창은 그대로
    assert "### 주식등의대량보유상황보고서(일반) (company: 삼성전자, date: 20261016, filer: 삼성물산)" in rendered


def _exec(day: str, name: str) -> dict:
    return {"rcept_dt": day, "repror": name, "isu_exctv_ofcps": "상무", "isu_exctv_rgist_at": "비등기임원",
            "sp_stock_lmp_cnt": "1", "sp_stock_lmp_irds_cnt": "1", "sp_stock_lmp_rate": "0.00"}


def _major(day: str, name: str) -> dict:
    return {"rcept_dt": day, "repror": name, "stkqy": "1", "stkrt": "1", "stkqy_irds": "0", "stkrt_irds": "0"}


def test_holdings_are_cut_at_analysis_date_newest_first(monkeypatch):
    # 서버 순서(오래된 순) 그대로. elestock 은 'YYYY-MM-DD', majorstock 명세는 'YYYYMMDD'.
    seen = _patch(
        monkeypatch,
        {
            "elestock.json": [_exec("2024-10-22", "가"), _exec("2025-03-01", "나"), _exec("2025-06-10", "다"), _exec("2026-01-05", "라")],
            "majorstock.json": [_major("20241025", "갑"), _major("20250601", "을"), _major("20251201", "병")],
        },
    )
    rendered = kr_official.get_normalized_insider_activity_dart("005930.KS", "2025-06-15", max_items=2)

    assert set(seen["elestock.json"]) == {"crtfc_key", "corp_code"}
    assert set(seen["majorstock.json"]) == {"crtfc_key", "corp_code"}
    # 반례: 종전에는 앞 2건(2024-10-22 가·2025-03-01 나)이었고 분석일 뒤 건도 섞일 수 있었다.
    assert rendered.index("2025-06-10: 다") < rendered.index("2025-03-01: 나")
    assert "가" not in rendered.split("### Major")[0] and "라" not in rendered
    assert "20250601: 을" in rendered and "20241025: 갑" in rendered and "병" not in rendered


def test_holdings_without_analysis_date_keep_all_newest_first(monkeypatch):
    # 대조: 분석일이 없으면 자르지 않고 최신순 max_items.
    _patch(monkeypatch, {"elestock.json": [_exec("2024-10-22", "가"), _exec("2026-01-05", "라")]})
    rendered = kr_official.get_normalized_insider_activity_dart("005930.KS", None, include_major_shareholders=False)
    assert rendered.index("2026-01-05: 라") < rendered.index("2024-10-22: 가")
