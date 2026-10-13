"""시간대 계약 — 국장 날짜는 컨테이너 `TZ` 에 영향받지 않아야 한다.

이 파일은 `scripts/tz-matrix-test.sh` 의 파이썬 쪽 대응물이다. 전체 스위트는 외부
의존이 무거워 이 환경에서 수집이 안 되므로, **계약 자체만** 의존 없이 고정한다.

배경: `8507514f`(2026-07-29) 에서 이 서비스가 UTC 로 돌아 09:00 KST 이전 naive
`datetime.now()` 가 전일을 가리켰다. 그때 수리는 컨테이너에 `TZ` 를 준 것이라
코드가 배포 설정에 업힌 채로 남았다. 지금은 존을 코드로 가져왔으므로, 그 사실을
**TZ 를 바꿔 가며** 검사한다.
"""

from __future__ import annotations

import importlib
import os
import time as _time
import unittest
from datetime import datetime, timedelta, timezone

from service.providers.adapters import _clock

# UTC+14 를 넣는 이유: KST(+9)/UTC(0) 만 보면 **부호가 같은 오류**를 놓친다.
# KST 를 넘어서는 오프셋이 있어야 "로컬 시계를 그대로 쓰는" 코드가 드러난다.
ZONES = ["UTC", "Asia/Seoul", "America/New_York", "Pacific/Kiritimati"]


class _TZ:
    """`TZ` 환경변수를 바꾸고 `time.tzset()` 으로 프로세스에 반영한다."""

    def __init__(self, name: str) -> None:
        self.name = name
        self._prev: str | None = None

    def __enter__(self) -> None:
        self._prev = os.environ.get("TZ")
        os.environ["TZ"] = self.name
        _time.tzset()

    def __exit__(self, *exc: object) -> None:
        if self._prev is None:
            os.environ.pop("TZ", None)
        else:
            os.environ["TZ"] = self._prev
        _time.tzset()


class KstClockContractTest(unittest.TestCase):
    def test_kst_today_compact_is_same_under_every_tz(self) -> None:
        """`TZ` 를 무엇으로 두든 국장 날짜는 하나다."""
        seen = set()
        for zone in ZONES:
            with _TZ(zone):
                importlib.reload(_clock)
                seen.add(_clock.kst_today_compact())
        self.assertEqual(
            len(seen), 1, f"TZ 에 따라 국장 날짜가 달라졌다: {sorted(seen)}"
        )

    def test_kst_today_compact_matches_utc_plus_9(self) -> None:
        """값이 실제로 KST 인지 — 같기만 하고 틀린 값일 수 있으므로 절대 기준과 댄다."""
        expected = (datetime.now(timezone.utc) + timedelta(hours=9)).strftime("%Y%m%d")
        with _TZ("Pacific/Kiritimati"):
            importlib.reload(_clock)
            self.assertEqual(_clock.kst_today_compact(), expected)

    def test_kst_naive_now_is_naive_and_kst(self) -> None:
        """naive 를 돌려줘야 기존 `strptime` 결과와 비교가 된다(aware 를 섞으면 TypeError)."""
        with _TZ("America/New_York"):
            importlib.reload(_clock)
            got = _clock.kst_naive_now()
        self.assertIsNone(got.tzinfo, "naive 여야 한다")
        expected = (datetime.now(timezone.utc) + timedelta(hours=9)).replace(tzinfo=None)
        self.assertLess(
            abs((got - expected).total_seconds()), 5, "KST 벽시계와 5초 이상 어긋난다"
        )

    def test_naive_datetime_now_would_have_failed(self) -> None:
        """판별 실험 — 종전 코드(naive `datetime.now()`)는 이 검사를 통과하지 못한다.

        이 테스트가 통과한다는 것은 위 검사들이 **실제로 판별력이 있다**는 뜻이다.
        (항상 참인 검사를 걸어 놓고 안심하는 것을 막는다.)
        """
        seen = set()
        for zone in ZONES:
            with _TZ(zone):
                seen.add(datetime.now().strftime("%Y%m%d%H"))
        self.assertGreater(
            len(seen), 1, "naive datetime.now() 가 TZ 에 반응하지 않는다 — 검사 무효"
        )


if __name__ == "__main__":
    unittest.main()
