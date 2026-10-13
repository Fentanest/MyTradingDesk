"""마켓 프롬프트의 기준가(reference price) 계약 (감사 P2 / U4 / U5).

번들은 같은 종목의 '가격'을 서로 다른 시점으로 여러 블록에 싣는다 — 거래소
스냅샷 `Current price: 1662000`, 일봉 기술지표 `Last close: 1,816,000.00`,
수급 히스토리의 `close=1816000.0`. 실측 격차 8.5% 는 실제 손절폭의 절반이다.

이 선택이 파이프라인 전체를 결정한다: `extract_reference_price_from_market_report`
가 마켓 리포트 본문에서 기준가를 정규식으로 뽑아 트레이더/RM/PM 의 단위 가드레일과
`structured_trade_plan.json` 의 `entry_price` 앵커가 되기 때문이다. 표기가 조금만
달라져도 가드레일이 통째로 꺼지므로, 프롬프트가 앵커 문장의 *형식*까지 못 박아야 한다.
"""

from __future__ import annotations

from tradingagents.agents.utils.agent_utils import (
    extract_reference_price_from_market_report,
)

from .analyst_prompt_render_test_support import render_analyst_prompt


def test_kr_market_prompt_pins_one_reference_price_with_a_fixed_form():
    prompt = render_analyst_prompt("market", "kr")

    assert "Pick exactly one of them as the reference price" in prompt
    assert "preferring the exchange snapshot whenever one is printed" in prompt
    assert "현재가: <숫자>원 (출처: <블록 이름>, 기준일:" in prompt
    assert "never average, blend, or silently switch between them" in prompt


def test_us_market_prompt_uses_the_english_anchor_form_only():
    prompt = render_analyst_prompt("market", "us")

    assert "Current Price: $<number> (source: <block name>, as of:" in prompt
    # 국장 전용 표기가 미장 프롬프트로 새면 안 된다.
    assert "현재가" not in prompt


def test_prescribed_anchor_forms_are_readable_by_the_downstream_extractor():
    """프롬프트가 시킨 표기를 하류 추출기가 실제로 읽어낼 수 있어야 가드레일이 켜진다."""
    kr_line = "현재가: 1,662,000원 (출처: Pre-fetched official KRX snapshot, 기준일: 미표기)"
    us_line = "Current Price: $180.25 (source: technical indicators, as of: not stated)"

    assert extract_reference_price_from_market_report(kr_line) == 1662000.0
    assert extract_reference_price_from_market_report(us_line) == 180.25


def test_exchange_multiples_rule_is_kr_only():
    """PER/PBR·시가총액은 KR 거래소 스냅샷에만 실린다 — 미장 프롬프트엔 죽은 문구다."""
    kr_prompt = render_analyst_prompt("market", "kr")
    us_prompt = render_analyst_prompt("market", "us")

    assert "exchange-published trailing multiples" in kr_prompt
    assert "state its earnings basis" in kr_prompt
    assert "exchange-published trailing multiples" not in us_prompt
