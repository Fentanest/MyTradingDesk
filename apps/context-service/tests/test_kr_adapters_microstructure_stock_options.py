"""옵션 체인은 나열이 아니라 **집계**로 실린다.

종전에는 `rows[:3]` 으로 앞 3행만 찍었다. KRX 가 콜을 먼저 주므로 실측 420행
(콜 210 / 풋 210)에서 풋이 통째로 사라졌고, 시장 애널리스트는 "풋 데이터 및
내재변동성 부재로 리스크 리버설·풋/콜 비율 산출 불가"라고 정확히 보고했다.
여기서 지키는 것은 개별 종목 문자열이 아니라 **포지셔닝 지표가 산출되는가** 다.
"""

from __future__ import annotations

from kr_microstructure_derivatives_test_support import render_derivatives_daily_snapshot


def test_puts_survive_the_chain_summary(monkeypatch):
    rendered = render_derivatives_daily_snapshot(monkeypatch)

    assert "### Stock options" in rendered
    # 콜만 남고 풋이 잘려나가던 회귀를 막는다.
    assert "calls 2 / puts 2" in rendered


def test_put_call_ratios_are_computed(monkeypatch):
    rendered = render_derivatives_daily_snapshot(monkeypatch)

    # 거래량 3300 / 6000 = 0.55, 미결제약정 10500 / 20000 = 0.53
    assert "Put/call volume ratio: 0.55" in rendered
    assert "Put/call open-interest ratio: 0.53" in rendered


def test_implied_volatility_is_carried_through(monkeypatch):
    """`IMP_VOLT` 는 응답에 있는데 종전 컬럼 후보에 없어 통째로 버려졌다."""
    rendered = render_derivatives_daily_snapshot(monkeypatch)

    assert "ATM implied vol" in rendered
    # 풋 35.60 - 콜 31.20 = +4.40pp (하방 헤지가 더 비싸다)
    assert "put-minus-call skew +4.40pp" in rendered
    assert "Implied vol across the chain: min 29.80 / max 35.60" in rendered


def test_open_interest_uses_the_real_column(monkeypatch):
    """실제 컬럼은 `ACC_OPNINT_QTY` 인데 종전엔 `ACC_` 접두를 빠뜨려 `-` 만 찍혔다."""
    rendered = render_derivatives_daily_snapshot(monkeypatch)

    assert "call 20,000 / put 10,500" in rendered


def test_other_underlyings_are_still_filtered_out(monkeypatch):
    rendered = render_derivatives_daily_snapshot(monkeypatch)

    assert "999,999" not in rendered
