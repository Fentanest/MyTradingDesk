"""시장별 거래일 시계 계약 — 날짜는 컨테이너 `TZ` 가 아니라 **시장**이 정한다.

`scripts/tz-matrix-test.sh` 의 tradingagents 쪽 대응물이다. 전체 스위트는 외부 의존이
무거워 이 환경에서 돌지 않으므로 계약만 의존 없이 고정한다.

배경은 `_market_clock` 모듈 주석 참조 — `analysis_date` 기본값이 시장 구분 없이
컨테이너 로컬 날짜(KST)로 만들어져, 미장 분석이 ET 로는 열리지도 않은 날을 기본값으로
받았다.
"""

from __future__ import annotations

import importlib
import sys
import unittest
from pathlib import Path

from tradingagents.web import _market_clock

_PY_SHARED_TESTS_DIR = Path(__file__).resolve().parents[2] / "py-shared" / "tests"
if str(_PY_SHARED_TESTS_DIR) not in sys.path:
    sys.path.insert(0, str(_PY_SHARED_TESTS_DIR))

from _adapter_test_support import (  # noqa: E402
    TZ_MATRIX_ZONES as ZONES,
    _TZ,
    naive_datetime_now_hour_marks,
    utc_offset_date,
)


class MarketClockContractTest(unittest.TestCase):
    def test_dates_are_stable_across_container_tz(self) -> None:
        """`TZ` 를 무엇으로 두든 시장별 날짜는 하나다."""
        for profile in ("kr", "us", "auto", None):
            seen = set()
            for zone in ZONES:
                with _TZ(zone):
                    importlib.reload(_market_clock)
                    seen.add(_market_clock.market_today_iso(profile))
            self.assertEqual(
                len(seen), 1, f"{profile!r} 날짜가 TZ 에 따라 달라졌다: {sorted(seen)}"
            )

    def test_kr_is_utc_plus_9(self) -> None:
        with _TZ("America/New_York"):
            importlib.reload(_market_clock)
            self.assertEqual(_market_clock.market_today_iso("kr"), utc_offset_date(9))

    def test_us_is_new_york_not_seoul(self) -> None:
        """미장 축은 ET 다 — 고정 오프셋이 아니라 IANA 존이어야 서머타임을 견딘다."""
        with _TZ("Asia/Seoul"):
            importlib.reload(_market_clock)
            us = _market_clock.market_today_iso("us")
            kr = _market_clock.market_today_iso("kr")
        # ET 는 UTC-4(EDT) 또는 UTC-5(EST). 둘 중 하나와 반드시 같아야 한다.
        self.assertIn(us, {utc_offset_date(-4), utc_offset_date(-5)})
        # KST 는 ET 보다 결코 뒤처지지 않는다(13~14시간 앞선다).
        self.assertGreaterEqual(kr, us)

    def test_auto_falls_back_to_kr(self) -> None:
        """`auto` 는 국장 축 — 이 값이 날짜 입력 max 로도 쓰이기 때문이다."""
        with _TZ("UTC"):
            importlib.reload(_market_clock)
            self.assertEqual(
                _market_clock.market_today_iso("auto"),
                _market_clock.market_today_iso("kr"),
            )
            self.assertEqual(
                _market_clock.market_today_iso("존재하지-않는-값"),
                _market_clock.market_today_iso("kr"),
            )

    def test_naive_now_would_have_failed(self) -> None:
        """판별 실험 — 종전 코드(naive `datetime.now()`)는 위 검사를 통과하지 못한다."""
        seen = naive_datetime_now_hour_marks(ZONES)
        self.assertGreater(len(seen), 1, "naive now 가 TZ 에 반응하지 않는다 — 검사 무효")


if __name__ == "__main__":
    unittest.main()
