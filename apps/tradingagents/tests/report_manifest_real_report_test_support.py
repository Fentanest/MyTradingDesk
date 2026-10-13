"""Verbatim decision-agent output from the 2026-07-27 ``000660.KS`` run.

Copied from ``data/tradingagents/home/reports/000660.KS/
TradingAgentsStrategy_logs/full_states_log_2026-07-27.json`` (``investment_plan``).
That run stored ``strategic_actions`` as the single string
``## 📊 포지션 구축 전략: Overweight`` and ``invalidators`` as
``["## 🚨 Invalidate / Revisit 조건"]`` — the entire entry/exit ladder was lost.

Keep this text byte-faithful. Reproducing the bug needs all of it: the label
line that ends in a space with nothing after it, the ``##`` heading opening the
value, the ``- **포지션 규모**:`` sub-bullets inside the block, and the
in-sentence decimals (``PER 10.8배``, ``-39.2%``, ``현재가(181.6만원)``).
"""

from __future__ import annotations


RESEARCH_PLAN_000660 = """**Recommendation**: Overweight

**Rationale**: Bull이 우세하나 사이클 경고를 완전히 기각할 수는 없다.

**Strongest Bull Reason**: 2026년 1분기 영업이익 37.6조 원(영업이익률 72%)이라는 사상 초유의 실적이 단순한 '사이클 정점'이 아니라 HBM 기술 독점에 기반한 '구조적 이익 체질 개선'의 결과이며, 연율 환산 PER 10.8배는 현재 주가(181.6만원, 52주 최고가 대비 -39.2%)에 사이클 리스크가 이미 과도하게 반영되었음을 의미한다.

**Strongest Bear Reason**: 반도체 50년 역사에서 영업이익률 72%는 지속 가능한 수준이 아니며, 2017년(55~65%)과 2021년(40~50%) 모두 12~18개월 내 40~60%의 실적 급감으로 이어졌다. 대차 잔고 15.46억 주(유통주식의 220%)와 외국인 보유율의 하락 전환(52.6%→52.36%)은 스마트 머니가 사이클 정점에서 이탈하고 있다는 경고 신호다.

**Decisive Factor**: 시장은 이미 사이클 리스크를 가격에 반영했다. 52주 최고가 대비 39.2% 하락한 현 주가에서 연율 환산 PER 10.8배는, 실적이 아직 꺾이지 않았고 2분기 전망도 '세전이익 100조 원'으로 호조가 예상되는 상황에서 지나치게 낮다.

**Adjacent Alternative**: Buy

**Why Not Adjacent Alternative**: Buy는 Bear의 사이클 경고를 완전히 기각하는 것이며, 이는 신중하지 못하다. Overweight는 비대칭적 기회(상방 +71%, 하방 -16%)를 포착하면서도 '구조적 변화' 가설에 올인하지 않는 균형 잡힌 접근이다.

**Strategic Actions**: {SP}

## 📊 포지션 구축 전략: Overweight

### 1. 초기 진입 (즉시 실행)
- **현재가(181.6만원) 근처에서 목표 비중의 50% 진입**
- 현재 PER 10.8배(연율 환산), 52주 최고가 대비 -39.2% 하락한 수준으로, 기술적 과매도 + 밸류에이션 매력 구간
- 시가총액 약 129.4조 원, 일평균 거래량 약 587만 주로 유동성 충분

### 2. 추가 매수 구간 (조건부)
- **1차 추가 매수: 170~175만원** (볼린저 밴드 하단 151.4만원 이전 지지 구간, 목표 비중의 +25%)
- **2차 추가 매수: 2,100만원 돌파 시** (SMA20 = 210.2만원, 단기 추세 전환 확인 후 +25%)
- 최종 목표 비중: 기존 포트폴리오 내 SK하이닉스 비중을 **벤치마크 대비 +20~30% 초과**

### 3. 핵심 촉매 (Catalyst)
- **8월 중순 2분기 실적 발표**: 메리츠증권 "세전이익 +100조원 도전" 전망. 영업이익 35~40조 원 유지 시 강력한 재평가 트리거
- **원화 약세(USD/KRW 1,466원)**: 매출의 90%+가 USD, 원화 약세 지속 시 추가 이익 증가
- **현금 36조 원 활용**: 자사주 매입·소각, 배당 확대(배당성향 10~15%→30%) 가능성
- **HBM4 개발 진전**: 2026년 하반기 본격 양산 예정, 차세대 성장 동력

### 4. 손절 및 리스크 관리
- **하드 스톱: 151.4만원** (볼린저 밴드 하단, SMA120=200일선 근처)
- **소프트 스톱: 170만원** 하회 3일 연속 지속 시 비중 50% 축소
- **포지션 규모**: 전체 포트폴리오 대비 최대 15~20% (Overweight 기준), 변동성(ATR 20.6만원, 일평균 11.4%)을 감안한 리스크 관리 필수

### 5. 익절 목표
- **1차 목표: 240~260만원** (PER 15~16배 수준, +32~43% 상승) → 진입 물량의 1/3 익절
- **2차 목표: 310만원** (메리츠증권 목표가, +71%) → 추가 1/3 익절
- **트레일링 스톱**: 240만원 돌파 이후 10% 트레일링 스톱 적용


**Invalidate / Revisit Conditions**: {SP}

## 🚨 Invalidate / Revisit 조건

### 즉시 비중 축소 (Underweight/Sell 전환) 트리거:
1. **2분기 실적 쇼크**: 영업이익이 25조 원 미만(전분기 대비 -33% 이상)으로 발표될 경우 — 이는 메모리 가격 하락이 본격화되었다는 신호
2. **삼성전자 HBM3E 엔비디아 퀄테스트 공식 통과 + SK하이닉스 HBM 점유율 60% 미만 하락 확인** — 경쟁 구도의 구조적 변화
3. **외국인 보유율 50% 하회** (현 52.36% → 50% 미만으로 2%p+ 추가 하락) — 스마트 머니의 본격적 이탈 확인
4. **VIX 25 돌파 + USD/KRW 1,550원 동시 발생** — 매크로 패닉 국면

### Revisit(재검토) 조건 — 4주 이내 재평가:
1. **기관 5거래일 연속 순매수** — 스마트 머니의 방향성 전환 확인
2. **주가 210만원(SMA20) 돌파 + MACD 히스토그램 양전환** — 기술적 반전 확인
3. **메모리 현물 가격(DDR5, NAND) 2주 연속 상승 반전** — 가격 사이클 재개 신호
4. **SK하이닉스 자사주 매입 공시** — 경영진의 주가 저평가 인식 확인

### 모니터링 지표 (주간 단위):
- 공매도 비율 추이 (현 2.25% → 5% 이상 재확대 시 경계)
- 대차 잔고 추이 (15.46억 주 → 14억 주 미만 감소 시 긍정)
- 외국인/기관 일별 순매수 동향
- USD/KRW 환율 및 VIX 지수
""".replace("{SP}", " ")


# The trader wrote its own levels; the Portfolio Manager then tightened the stop
# during the risk debate (complete_report.md:3204-3213) and its numbers are the
# ones the desk is authorised to execute.
TRADER_PLAN_000660 = """**Action**: Buy

**Reasoning**: 목표 비중의 50%만 우선 진입하고 조건부 추가 매수 구간을 활용하는 단계적 접근이 적절합니다.

**Entry Price**: 1816000.0

**Stop Loss**: 1514000.0

**Take Profit**: 2400000.0

**Position Sizing**: 포트폴리오 대비 최대 15~20%

FINAL TRANSACTION PROPOSAL: **BUY**"""


PORTFOLIO_DECISION_000660 = """**Rating**: Overweight

**Executive Summary**: 현재가 근처에서 목표 비중의 절반을 담고 1차 손절을 상향 조정한다.

**Action Now**: 초기 진입분 50% 즉시 집행

**Size Bias**: 포트폴리오의 7.5~10%

**Confidence**: Medium

**Investment Thesis**: 사이클 리스크는 이미 가격에 반영되었고 2분기 실적이 촉매다.

**Top 3 Reasons**: 1) HBM 점유율 2) PER 10.8배 3) 현금 36조 원

**Invalidate / Revisit Conditions**: 1차 손절 1,750,000원 이탈; 외국인 보유율 50% 하회

**Entry Price**: 1816000

**Stop Loss**: 1750000

**Price Target**: 2400000

**Time Horizon**: 3~6개월"""
