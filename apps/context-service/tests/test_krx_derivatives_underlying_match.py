"""개별주식 파생 행은 기초자산 **이름**으로만 식별된다.

KRX `eqsfu_stk_bydd_trd`(주식선물) / `eqsop_bydd_trd`(주식옵션) 데이터셋의 필드는
`BAS_DD/PROD_NM/MKT_NM/ISU_CD/ISU_NM/TDD_CLSPRC/...` 뿐이고 **기초자산 종목코드 필드가
아예 없다**. `ISU_CD`(`A5068000`)는 파생상품 자신의 표준코드라 기초주식 코드(`000660`)와
무관하다.

종전 매처는 `STK_CD`/`ULY_STK_CD` 같은 없는 필드에서 코드를 찾았고, 결과적으로
**어떤 국장 종목에서도 영원히 0건**이었다. 호출부는 그걸 "이 날짜엔 없나 보다"로 읽고
후보 날짜 5개를 전부 순회해 실측 60.1초를 태운 뒤 188자짜리 "unavailable"을 반환했다.
SK하이닉스 선물 11건·옵션 420건이 바로 그 응답 안에 들어 있었는데도.
"""

from __future__ import annotations

import pytest

from service.providers.adapters.kr_krx import (
    _find_derivative_rows_for_ticker,
    _match_derivative_row,
    underlying_name_from_product,
)


def _futures_row(prod_nm, **extra):
    row = {
        "BAS_DD": "20260727",
        "PROD_NM": prod_nm,
        "MKT_NM": "정규",
        "ISU_CD": "A5068000",
        "ISU_NM": f"{prod_nm.rsplit(' ', 1)[0]} F 202608 ",
        "TDD_CLSPRC": "1821000.00",
    }
    row.update(extra)
    return row


# --------------------------------------------------------------------------
# 상품명에서 기초자산 이름 뽑기
# --------------------------------------------------------------------------


@pytest.mark.parametrize(
    "product, expected",
    [
        ("SK하이닉스 선물", "SK하이닉스"),
        ("SK하이닉스 옵션", "SK하이닉스"),
        ("HD한국조선해양 옵션", "HD한국조선해양"),
        ("BGF리테일 선물", "BGF리테일"),
        ("  CJ대한통운 선물  ", "CJ대한통운"),
    ],
)
def test_product_name_yields_the_underlying(product, expected):
    assert underlying_name_from_product(product) == expected


@pytest.mark.parametrize("empty", [None, "", "   "])
def test_missing_product_name_is_empty(empty):
    assert underlying_name_from_product(empty) == ""


# --------------------------------------------------------------------------
# 매칭
# --------------------------------------------------------------------------


def test_the_underlying_name_matches_its_own_derivative():
    assert _match_derivative_row(_futures_row("SK하이닉스 선물"), "000660", "SK하이닉스")


def test_the_stock_code_alone_never_matches_this_dataset():
    """회귀 방지의 핵심. 이 데이터셋에는 기초자산 코드가 없다."""
    assert not _match_derivative_row(_futures_row("SK하이닉스 선물"), "000660", None)


def test_prefix_collisions_do_not_leak():
    """실측 210종 기초자산 중 42쌍이 접두 충돌이다 (`SK` ⊂ `SK하이닉스`).

    startswith 로 매칭하면 `SK`(034730) 조회에 `SK하이닉스`·`SK이노베이션` 등
    10종의 파생이 통째로 딸려 들어와 **남의 종목 데이터를 리포트에 싣는다**.
    """
    sk_rows = [
        _futures_row("SK 선물"),
        _futures_row("SK하이닉스 선물"),
        _futures_row("SK이노베이션 선물"),
        _futures_row("SKC 선물"),
    ]

    matched = [row for row in sk_rows if _match_derivative_row(row, "034730", "SK")]

    assert len(matched) == 1
    assert matched[0]["PROD_NM"] == "SK 선물"


def test_the_longer_name_does_not_grab_the_shorter_one():
    rows = [_futures_row("SK 선물"), _futures_row("SK하이닉스 선물")]

    matched = [r for r in rows if _match_derivative_row(r, "000660", "SK하이닉스")]

    assert [r["PROD_NM"] for r in matched] == ["SK하이닉스 선물"]


def test_an_explicit_underlying_code_field_still_works():
    """코드를 싣는 다른 데이터셋을 위한 폴백은 남아 있어야 한다."""
    row = _futures_row("무언가 선물", ULY_STK_CD="000660")

    assert _match_derivative_row(row, "000660", None)


# --------------------------------------------------------------------------
# 후보 날짜 루프가 언제 멈추는가
# --------------------------------------------------------------------------


def _fake_request(responses):
    """basDd -> 응답 을 돌려주고 호출된 날짜를 기록한다."""
    seen = []

    def _request(api_id, params=None, *, timeout_seconds=None):
        date = (params or {}).get("basDd")
        seen.append(date)
        return responses.get(date, {"ok": True, "payload": {"OutBlock_1": []}, "error": None})

    return _request, seen


def _ok(rows):
    return {"ok": True, "payload": {"OutBlock_1": rows}, "error": None}


def _fail(error):
    return {"ok": False, "payload": None, "error": error}


def test_a_transport_failure_stops_immediately(monkeypatch):
    """전송 실패는 '그 날짜에 없다'가 아니라 'API 를 못 쓴다'는 뜻이다.

    종전에는 여기서 continue 해 8초 타임아웃 x 5후보 x 2API = 최악 80초를 태웠다.
    """
    request, seen = _fake_request({"20260728": _fail("The read operation timed out")})
    monkeypatch.setattr("service.providers.adapters.kr_krx._request_krx", request)
    monkeypatch.setattr(
        "service.providers.adapters.kr_krx._candidate_dates",
        lambda _d: ["20260728", "20260727", "20260724", "20260723", "20260722"],
    )

    rows, date, error = _find_derivative_rows_for_ticker(
        "eqsop_bydd_trd", "000660", None, underlying_name="SK하이닉스"
    )

    assert rows == [] and date is None
    assert "timed out" in error
    assert seen == ["20260728"], "첫 실패에서 멈춰야 한다"


def test_an_unpublished_date_advances_to_the_next(monkeypatch):
    """당일 장중/휴장일은 데이터셋이 통째로 비어 있다 — 이건 다음 날짜로 넘어가야 한다."""
    request, seen = _fake_request(
        {
            "20260728": _ok([]),
            "20260727": _ok([_futures_row("SK하이닉스 선물")]),
        }
    )
    monkeypatch.setattr("service.providers.adapters.kr_krx._request_krx", request)
    monkeypatch.setattr(
        "service.providers.adapters.kr_krx._candidate_dates",
        lambda _d: ["20260728", "20260727", "20260724"],
    )

    rows, date, error = _find_derivative_rows_for_ticker(
        "eqsfu_stk_bydd_trd", "000660", None, underlying_name="SK하이닉스"
    )

    assert len(rows) == 1 and date == "20260727" and error is None
    assert seen == ["20260728", "20260727"]


def test_a_published_date_without_this_underlying_stops(monkeypatch):
    """데이터셋은 있는데 이 종목이 없다 = 상장 파생이 없는 종목.

    더 과거를 뒤져도 결과가 달라지지 않으므로 후보를 더 태우면 안 된다.
    """
    request, seen = _fake_request(
        {"20260728": _ok([_futures_row("삼성전자 선물"), _futures_row("NAVER 선물")])}
    )
    monkeypatch.setattr("service.providers.adapters.kr_krx._request_krx", request)
    monkeypatch.setattr(
        "service.providers.adapters.kr_krx._candidate_dates",
        lambda _d: ["20260728", "20260727", "20260724", "20260723", "20260722"],
    )

    rows, date, error = _find_derivative_rows_for_ticker(
        "eqsfu_stk_bydd_trd", "000660", None, underlying_name="SK하이닉스"
    )

    assert rows == [] and date is None
    assert "No listed stock derivatives" in error
    assert seen == ["20260728"], "게시된 날짜에 없으면 과거를 뒤지지 않는다"


def test_an_unauthorized_key_stops_immediately(monkeypatch):
    request, seen = _fake_request(
        {"20260728": {"ok": True, "payload": {"respCode": "401"}, "error": None}}
    )
    monkeypatch.setattr("service.providers.adapters.kr_krx._request_krx", request)
    monkeypatch.setattr(
        "service.providers.adapters.kr_krx._candidate_dates",
        lambda _d: ["20260728", "20260727"],
    )

    rows, _date, error = _find_derivative_rows_for_ticker(
        "eqsop_bydd_trd", "000660", None, underlying_name="SK하이닉스"
    )

    assert rows == [] and "not authorized" in error
    assert seen == ["20260728"]
