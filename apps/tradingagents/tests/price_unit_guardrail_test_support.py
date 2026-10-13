"""Shared fixtures for the KRW price-unit guardrail / sanitizer tests.

Every string here is copied verbatim from a real 000660.KS run
(``reports/by_date/2026-07-27/000660.KS/afa381acb4cf``) so the regression tests
pin the behaviour against text an LLM actually produced, not against text
invented to match the regexes.
"""

from __future__ import annotations

KR_TICKER = "000660.KS"
KQ_TICKER = "247540.KQ"
US_TICKER = "NVDA"

# 그 런의 마켓 리포트가 보고한 현재가.
KR_REFERENCE_PRICE = 1_816_000.0

# 실제 리포트에 등장한 '가격이 아닌 KRW 수량'들. 전부 8~12배 창 근처라 문맥
# 없이 스캔하면 조용히 10배로 부풀려진다.
NON_PRICE_KRW_LINES = (
    "| **변동성** | ATR(14) | 206,328원 (11.4%) | ⚠️ 고변동 | 높음 | 급등/급락 가능성 모두 높음 |",
    "- 변동성: ATR 206,328원(일 11.4%), 예측 불가능한 급등/급락 가능",
    "**가장 중요한 신호: ATR(14) 206,328원 = 일평균 변동폭 11.4%.**",
    "- 주당 배당금 210,000원 가정",
    "1. **\"오늘매수자들은160정도보면될듯\"** (감당되겄냐): 160,000원선을 단기 저점 또는 지지선으로 보는 시각.",
    "포트폴리오 대비 2,000만원 매수",
    "총 매수 금액 2,000만원 한도",
    "밴드 폭 이격이 1,175,785원으로 거의 현재가의 65%에 달함",
    "**리스크-리워드 비율:** 하방 282,000원 vs 상방 104,000원 = **1:0.37**",
)

# 값은 맞지만 8~12배 창 밖이라 어느 쪽 구현으로도 건드리면 안 되는 실제 가격들.
CORRECT_PRICE_LINES = (
    "- **현재가 1,816,000원**은 52주 최고가(2,987,000원) 대비 **39.2% 하락**한 수준입니다.",
    "메리츠증권이 목표주가 3,100,000원(현재가 대비 약 2배 수준)에 BUY 의견을 제시.",
    "**목표가: 1,534,000원** (SMA120 = 200일선, Market)",
    "- **1차 추가 매수: 170~175만원**",
    "조건부 추가: 170~175만원 구간에서 +25%, 210만원 돌파 시 잔여 +25%",
)

# RM 이 실제로 낸 10배 오류 한 건.
RM_TEN_TIMES_TOO_HIGH = (
    "- **2차 추가 매수: 2,100만원 돌파 시** (SMA20 = 210.2만원, 단기 추세 전환 확인 후 +25%)"
)
RM_TEN_TIMES_TOO_HIGH_FIXED = (
    "- **2차 추가 매수: 210만원 돌파 시** (SMA20 = 210.2만원, 단기 추세 전환 확인 후 +25%)"
)

# 미장 가드레일 문구는 이 리팩터링 범위 밖이다. 바이트 단위로 고정해 둔다.
US_GUARDRAIL_AT_189_50 = (
    " Current reference price from the market report is approximately "
    "189.50 USD. Keep every entry price, stop-loss, and "
    "price target in the same USD unit scale."
)
