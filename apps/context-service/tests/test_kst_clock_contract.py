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
import sys
import unittest
from datetime import UTC, datetime, timedelta
from pathlib import Path

from service.providers.adapters import _clock

_PY_SHARED_TESTS_DIR = Path(__file__).resolve().parents[2] / "py-shared" / "tests"
if str(_PY_SHARED_TESTS_DIR) not in sys.path:
    sys.path.insert(0, str(_PY_SHARED_TESTS_DIR))

from _adapter_test_support import (
    _TZ,
    naive_datetime_now_hour_marks,
)
from _adapter_test_support import (
    TZ_MATRIX_ZONES as ZONES,
)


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
        expected = (datetime.now(UTC) + timedelta(hours=9)).strftime("%Y%m%d")
        with _TZ("Pacific/Kiritimati"):
            importlib.reload(_clock)
            self.assertEqual(_clock.kst_today_compact(), expected)

    def test_kst_naive_now_is_naive_and_kst(self) -> None:
        """naive 를 돌려줘야 기존 `strptime` 결과와 비교가 된다(aware 를 섞으면 TypeError)."""
        with _TZ("America/New_York"):
            importlib.reload(_clock)
            got = _clock.kst_naive_now()
        self.assertIsNone(got.tzinfo, "naive 여야 한다")
        expected = (datetime.now(UTC) + timedelta(hours=9)).replace(tzinfo=None)
        self.assertLess(
            abs((got - expected).total_seconds()), 5, "KST 벽시계와 5초 이상 어긋난다"
        )

    def test_naive_datetime_now_would_have_failed(self) -> None:
        """판별 실험 — 종전 코드(naive `datetime.now()`)는 이 검사를 통과하지 못한다.

        이 테스트가 통과한다는 것은 위 검사들이 **실제로 판별력이 있다**는 뜻이다.
        (항상 참인 검사를 걸어 놓고 안심하는 것을 막는다.)
        """
        seen = naive_datetime_now_hour_marks(ZONES)
        self.assertGreater(
            len(seen), 1, "naive datetime.now() 가 TZ 에 반응하지 않는다 — 검사 무효"
        )


if __name__ == "__main__":
    unittest.main()
