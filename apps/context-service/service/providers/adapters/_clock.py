"""시장별 벽시계 — 어댑터가 "오늘" 을 만들 때 쓰는 출처.

# 왜 있나

이 저장소의 시간대 규약은 **"존을 코드에 명시한다"** 이다. 컨테이너 `TZ` 는 로그 표시
전용이고 저장값·판정·비교에는 영향을 주지 않는다. 이유는 셋이다:

* **시장이 둘인데 컨테이너 로컬 존은 하나다.** 미장 경계는 ET 로 계산해야 하므로
  (AGENTS.md 규칙 14) 어차피 코드가 존을 들어야 한다.
* **배포 설정이 데이터의 뜻을 바꾸면 안 된다.** naive 시계가 거래일을 정하면
  compose 한 줄이 조회 구간과 사업연도를 조용히 바꾼다.
* **실패가 조용하다.** 존이 암묵이면 틀렸을 때 에러가 아니라 *다른 날짜*가 나온다.

# 실제로 데인 적이 있다

`8507514f`(2026-07-29): 이 서비스가 `TZ` 없이 UTC 로 돌아, 09:00 KST 이전에는 naive
`datetime.now()` 가 **전일**을 가리켰다. 분석일자가 하루 뒤처지고 프롬프트의
"Today's date" 가 어긋나 당일 호재가 "익일 예고" 로 할인됐다. 당시 수리는 컨테이너에
`TZ: Asia/Seoul` 을 준 것이었는데, 그러면 **이 코드가 컨테이너 설정에 업힌 채로 남는다.**
여기서는 존을 코드로 가져와 그 의존을 끊는다.

`b38f321c`(2026-07-30) 도 같은 뿌리다: "context-service 가 UTC 날짜를 거래일로 썼다.
KRX 정규장은 우연히 맞았지만 NXT 프리마켓(08:01 KST)은 UTC 로 전날이라 거래일이 밀린다."

# 시장별 날짜

미장 날짜는 `et_now()`의 America/New_York 벽시계를 사용한다.

KST와 ET는 별도 IANA 계약을 유지한다. service 상위 계층의 시계는
adapters 격리 경계를 거슬러 import하지 않는다.
"""

from __future__ import annotations

from datetime import datetime

from mtd_shared import market_clock as _market_clock

# `timezone(timedelta(hours=9))` 가 아니라 IANA 존을 쓴다 — KST 는 현재 고정 오프셋이라
# 결과가 같지만, 존 이름을 남겨 두면 이 값이 "한국 시간" 이라는 의도가 코드에 남는다.
KST = _market_clock.KST
ET = _market_clock.ET


def kst_now() -> datetime:
    """국장 벽시계의 현재 시각(tz-aware)."""
    return _market_clock.kst_now(now_fn=datetime.now)


def kst_naive_now() -> datetime:
    """국장 벽시계의 현재 시각을 **naive** 로 돌려준다.

    naive 끼리 비교하는 기존 코드(`datetime.strptime(...)` 결과와의 대소 비교)에
    그대로 끼워 넣기 위한 것이다. tz-aware 를 섞으면 `TypeError` 가 난다.
    """
    return kst_now().replace(tzinfo=None)


def kst_today_compact() -> str:
    """국장 벽시계 날짜를 `YYYYMMDD` 로. KRX/DART 조회 일자 형식이다."""
    return _market_clock.kst_today_compact(now_fn=datetime.now)


def et_now() -> datetime:
    """미장 벽시계의 현재 시각(tz-aware, DST 반영)."""
    return _market_clock.et_now(now_fn=datetime.now)
