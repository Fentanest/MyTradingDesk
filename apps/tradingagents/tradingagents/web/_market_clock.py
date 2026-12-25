"""시장별 거래일 시계 — "오늘" 은 시장마다 다르다.

# 왜 있나

`analysis_date` 기본값이 **시장 구분 없이** 컨테이너 로컬 날짜(KST)로 만들어졌다.
그래서 미장 분석을 아침에 넣으면 **ET 로는 아직 열리지도 않은 날**이 기본값이 된다.

    2026-08-19 09:00 KST  =  2026-08-18 20:00 ET
    → 기본 analysis_date = 2026-08-19 인데, 미국의 마지막 완료 세션은 08-18 이다.

이건 `8507514f`(2026-07-29) 가 국장에서 고친 사고의 **거울상**이다. 그때는 컨테이너가
UTC 라 09:00 KST 이전 국장 분석일자가 하루 **뒤처졌고**, 증상은 "번들 뉴스는 전부
07/29 인데 프롬프트의 Today's date 는 07-28 이라 당일 호재가 익일 예고로 할인되고
갭하락이 장중 급락으로 오독" 이었다. 미장은 반대로 하루 **앞선다**.

# 규약

시간대는 **코드에 명시한다.** 컨테이너 `TZ` 는 로그 표시 전용이고 어떤 판정에도
영향을 주지 않는다(`scripts/tz-matrix-test.sh` 가 검사한다). 미장 축은 고정 오프셋이
아니라 **IANA `America/New_York`** 이어야 한다 — 서머타임 전환에서 반드시 깨지기
때문이다(AGENTS.md 규칙 14).

# 이것은 "거래일" 이 아니라 "그 시장의 벽시계 날짜" 다

휴장일·주말 롤백은 하지 않는다. 종전 동작(`datetime.now().date()`)과 같은 성격이되
**존만 시장에 맞춘 것**이다. 거래일 판정이 필요해지면 그건 별개 계층이다.

웹 제출 경로뿐 아니라 graph/dataflow가 같은 시장 날짜 의미를 쓸 때도 이 모듈을
채택한다. context-service의 `adapters/_clock.py`를 가져오지 않는 이유는 두 서비스의
격리 경계가 의도된 fork이기 때문이다. 두 구현은 계약 테스트로만 동조한다.
"""

from __future__ import annotations

from mtd_shared.market_clock import (
    DEFAULT_ZONE_KEY,
    MARKET_ZONES,
    market_now,
    market_today,
    market_today_iso,
    market_zone,
)

__all__ = [
    "DEFAULT_ZONE_KEY",
    "MARKET_ZONES",
    "market_now",
    "market_today",
    "market_today_iso",
    "market_zone",
]
