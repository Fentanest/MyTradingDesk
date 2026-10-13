from __future__ import annotations

from service.providers.adapters import kr_krx


def load_future_clamped_candidates():
    # 기대값을 **국장 벽시계**로 만든다. 종전에는 `kr_krx.datetime.now()`(naive
    # 로컬)라 프로덕션이 KST 로 고정된 뒤 컨테이너 TZ 가 KST 가 아닐 때 어긋났다
    # (`TZ=America/New_York` 에서 현지 08-18 vs 국장 08-19). 조회일자는 컨테이너가
    # 어디서 돌든 한국 날짜여야 하므로 **테스트 쪽을 프로덕션에 맞춘다.**
    base = kr_krx.kst_naive_now().replace(hour=0, minute=0, second=0, microsecond=0)
    while base.weekday() >= 5:
        base = base - kr_krx.timedelta(days=1)

    candidates = kr_krx._candidate_dates("2099-12-31")
    return base.strftime("%Y%m%d"), candidates
