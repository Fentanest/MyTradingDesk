from __future__ import annotations

from kr_microstructure_derivatives_test_support import render_derivatives_daily_snapshot


def test_get_derivatives_daily_snapshot_krx_renders_stock_futures_section(monkeypatch):
    rendered = render_derivatives_daily_snapshot(monkeypatch)

    assert "KRX derivatives daily trading snapshot for 005930.KS" in rendered
    assert "Underlying stock code: 005930" in rendered
    assert "### Stock futures" in rendered
    assert "삼성전자F 202606" in rendered
    assert "open_interest=8300" in rendered
    assert "contract_month=202606" in rendered


def test_other_underlyings_do_not_leak_into_the_section(monkeypatch):
    """같은 응답에 실린 다른 기초자산의 파생이 새어 들어오면 안 된다.

    실제 응답은 하루치 전 종목(선물 2,270행 / 옵션 12,948행)을 통째로 담는다.
    필터가 느슨하면 남의 종목 선물 가격이 이 종목 리포트에 실린다.
    """
    rendered = render_derivatives_daily_snapshot(monkeypatch)

    assert "삼성전자F 202606" in rendered
    assert "삼성전기" not in rendered
    assert "99999" not in rendered
