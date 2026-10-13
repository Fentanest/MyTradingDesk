"""요청 간격 스로틀은 **락을 쥔 채 자면 안 된다**.

종전 KIS 구현은 LS 전환과 함께 제거됐다. 남은 `_throttle_krx_requests`는
`with lock:` 안에서 `time.sleep()` 을 호출했다. 그러면 락이 sleep 시간만큼 잡혀 있어
대기 중인 다른 스레드는 자기 차례를 계산조차 못 하고 줄줄이 직렬화된다.

실측 증상: 동시 3건 번들 빌드에서 세 `market_microstructure` 태스크가 **8ms 안에
동시 종료**하는 배리어 패턴(69.8s/62.1s/51.7s — 시작 시각 차이와 정확히 일치).

KRX 쪽은 더 나쁘다 — 같은 락이 요청 캐시와 in-flight 맵도 지키므로, 락을 쥔 채 자면
**이미 캐시에 있는 응답을 받으려던 스레드까지** 남의 스로틀 대기에 막힌다.

여기서 지키는 것은 "간격이 지켜지는가"와 "간격 대기 중에 락이 풀려 있는가" 둘 다다.
"""

from __future__ import annotations

import threading
import time

import pytest

from service.providers.adapters import kr_krx

THROTTLES = [
    pytest.param(
        kr_krx,
        "_throttle_krx_requests",
        "_REQUEST_LOCK",
        "KRX_MIN_INTERVAL_SECONDS",
        id="krx",
    ),
]


@pytest.mark.parametrize("module, fn_name, lock_name, spacing_name", THROTTLES)
def test_the_lock_is_free_while_the_throttle_sleeps(
    module, fn_name, lock_name, spacing_name, monkeypatch
):
    """스로틀이 자는 동안 다른 스레드가 락을 잡을 수 있어야 한다."""
    monkeypatch.setattr(module, spacing_name, 0.4)
    throttle = getattr(module, fn_name)
    lock = getattr(module, lock_name)

    throttle()  # 첫 호출은 즉시 통과하며 다음 슬롯을 예약한다

    acquired = threading.Event()

    def _grab_the_lock():
        # 스로틀이 자기 시작할 시간을 준 뒤 락을 노린다.
        time.sleep(0.05)
        if lock.acquire(timeout=0.2):
            acquired.set()
            lock.release()

    grabber = threading.Thread(target=_grab_the_lock)
    grabber.start()
    throttle()  # 두 번째 호출은 간격만큼 잔다
    grabber.join()

    assert acquired.is_set(), "간격 대기 중에 락이 잡혀 있으면 안 된다"


@pytest.mark.parametrize("module, fn_name, lock_name, spacing_name", THROTTLES)
def test_the_spacing_is_still_enforced(
    module, fn_name, lock_name, spacing_name, monkeypatch
):
    """락을 놓는다고 간격이 무너지면 안 된다 — 그건 레이트리밋 위반이다."""
    monkeypatch.setattr(module, spacing_name, 0.15)
    throttle = getattr(module, fn_name)

    throttle()
    started = time.monotonic()
    throttle()
    elapsed = time.monotonic() - started

    assert elapsed >= 0.15 * 0.9


@pytest.mark.parametrize("module, fn_name, lock_name, spacing_name", THROTTLES)
def test_concurrent_callers_are_spread_not_stacked(
    module, fn_name, lock_name, spacing_name, monkeypatch
):
    """N개 스레드가 동시에 들어오면 각자 0, s, 2s... 슬롯을 받아야 한다.

    슬롯 예약이 없으면 여러 스레드가 같은 `now` 를 읽고 동시에 통과해
    레이트리밋을 넘기거나, 반대로 락 경합으로 필요 이상 느려진다.
    """
    spacing = 0.1
    monkeypatch.setattr(module, spacing_name, spacing)
    throttle = getattr(module, fn_name)
    workers = 5

    throttle()
    stamps: list[float] = []
    stamps_lock = threading.Lock()
    barrier = threading.Barrier(workers)

    def _worker():
        barrier.wait()
        throttle()
        with stamps_lock:
            stamps.append(time.monotonic())

    threads = [threading.Thread(target=_worker) for _ in range(workers)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()

    stamps.sort()
    gaps = [b - a for a, b in zip(stamps, stamps[1:])]
    # 서로 겹치지 않게 흩어졌는지 — 간격의 최소 80% 는 벌어져야 한다.
    assert all(gap >= spacing * 0.8 for gap in gaps), gaps
    # 그리고 전체가 필요 이상으로 늘어지지도 않아야 한다.
    assert stamps[-1] - stamps[0] <= spacing * workers * 1.5


def test_krx_failures_are_not_cached_as_long_as_successes():
    """일시적 타임아웃 한 번이 15분간 굳으면 안 된다.

    실측: 옵션 데이터셋이 8초 타임아웃에 걸리자 그 뒤 모든 번들이 캐시된 같은 실패를
    재생했다. 성공은 길게, 실패는 짧게 기억해야 회복이 가능하다.
    """
    assert kr_krx.KRX_FAILURE_CACHE_TTL_SECONDS < kr_krx.KRX_CACHE_TTL_SECONDS


def test_the_derivatives_timeout_exceeds_the_observed_response_time():
    """개별주식 옵션 데이터셋은 12,948행이 통째로 내려온다(콜드 실측 9.9s).

    공용 기본값 8초로는 정상 응답이 **항상** 타임아웃으로 버려졌다.
    """
    assert kr_krx.KRX_DERIVATIVES_TIMEOUT_SECONDS > 9.9
    assert kr_krx.KRX_DERIVATIVES_TIMEOUT_SECONDS > kr_krx.KRX_REQUEST_TIMEOUT_SECONDS
