"""국민연금 지분공시 일별 스케줄러.

매 영업일:
* KRX 정규장 마감 이후 1회(기본 16:05 KST) — 당일 접수 지분공시 변동 브리핑
* NXT(넥스트레이드) 마감 이후 1회(기본 20:15 KST) — 장후 추가 접수분 재검사

시각은 env로 조정(NPS_KRX_BRIEF_KST / NPS_NXT_BRIEF_KST, "HH:MM"). 상태 마커로
중복 실행을 막고 재기동에도 하루 1회를 보장한다. 공휴일은 별도 감지하지 않으며,
그런 날은 접수분이 없어 "변동 없음" 브리핑이 되어 무해하다.
"""

from __future__ import annotations

import logging
import os
import threading

from .nps_store import (
    _has_ran,
    get_holdings,
    kst_now,
    run_daily_briefing,
    seed_briefing_if_empty,
)

logger = logging.getLogger(__name__)


def _parse_hhmm(value: str, default: tuple[int, int]) -> tuple[int, int]:
    try:
        hh, mm = value.strip().split(":", 1)
        return int(hh), int(mm)
    except Exception:  # noqa: BLE001
        return default


class NpsDailyScheduler:
    def __init__(self, *, poll_seconds: int = 300) -> None:
        self._poll = max(60, poll_seconds)
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None
        self._krx = _parse_hhmm(os.getenv("NPS_KRX_BRIEF_KST", "16:05"), (16, 5))
        self._nxt = _parse_hhmm(os.getenv("NPS_NXT_BRIEF_KST", "20:15"), (20, 15))

    def start(self) -> None:
        if self._thread is not None:
            return
        self._thread = threading.Thread(target=self._loop, name="nps-scheduler", daemon=True)
        self._thread.start()
        logger.info(
            "NPS scheduler started (KRX %02d:%02d, NXT %02d:%02d KST)",
            self._krx[0], self._krx[1], self._nxt[0], self._nxt[1],
        )
        # 최초 기동 시 보유 스냅샷/브리핑이 없으면 백그라운드로 시딩
        threading.Thread(target=self._seed, name="nps-seed", daemon=True).start()

    def stop(self) -> None:
        self._stop.set()

    def _seed(self) -> None:
        try:
            get_holdings()
        except Exception as exc:  # noqa: BLE001
            logger.warning("NPS holdings seed failed: %s", exc)
        try:
            seed_briefing_if_empty()
        except Exception as exc:  # noqa: BLE001
            logger.warning("NPS briefing seed failed: %s", exc)

    def _loop(self) -> None:
        # 기동 직후 한 번 즉시 점검(마감 시각을 이미 지난 상태로 재기동된 경우 보강).
        self._tick()
        while not self._stop.wait(self._poll):
            self._tick()

    def _tick(self) -> None:
        now = kst_now()
        if now.weekday() >= 5:  # 토/일
            return
        date = now.strftime("%Y%m%d")
        minutes = now.hour * 60 + now.minute
        for session, (hh, mm) in (("KRX", self._krx), ("NXT", self._nxt)):
            trigger = hh * 60 + mm
            if minutes >= trigger and not _has_ran(date, session):
                try:
                    run_daily_briefing(session, session_date=date)
                except Exception as exc:  # noqa: BLE001
                    logger.warning("NPS %s briefing run failed: %s", session, exc)


_SCHEDULER: NpsDailyScheduler | None = None


def start_nps_scheduler() -> None:
    global _SCHEDULER
    if _SCHEDULER is not None:
        return
    if os.getenv("NPS_SCHEDULER_ENABLED", "true").strip().lower() not in {"1", "true", "yes", "on"}:
        logger.info("NPS scheduler disabled via NPS_SCHEDULER_ENABLED")
        return
    _SCHEDULER = NpsDailyScheduler()
    _SCHEDULER.start()
