"""Background bundle refresher.

Proactively rebuilds recently-requested context bundles before their TTL expires, so the
durable store always holds the latest revision. Two effects:

* New upstream data (community/news/policy/…) is picked up on a timer instead of only
  when the next user happens to request the bundle — i.e. "check for new data in the
  background and surface it as it arrives".
* The always-latest consumer (TradingAgents) reads a copy the scheduler just kept fresh,
  so it gets the newest data without paying a synchronous rebuild on every call.

The refresher does NOT track build times itself; it calls the same load-or-build path
with a tight ``max_staleness_seconds`` so that path decides to rebuild or serve cached.
"""

from __future__ import annotations

import logging
import threading
import time
from collections.abc import Callable

from ._periodic_scheduler import PeriodicScheduler

logger = logging.getLogger(__name__)

# (market, cache_ticker, analysis_date, scope)
RegistryKey = tuple[str, str, str, str]

# refresh(market, ticker, analysis_date, scope) -> None
RefreshCallable = Callable[[str, str, str, str], None]
DispatchAllowedCallable = Callable[[], bool]


class BundleRefresher(PeriodicScheduler):
    thread_name = "context-bundle-refresher"
    initial_tick = False

    def __init__(
        self,
        refresh: RefreshCallable,
        *,
        interval_seconds: int,
        active_window_seconds: int,
        dispatch_allowed: DispatchAllowedCallable | None = None,
    ) -> None:
        super().__init__(poll_seconds=max(15, int(interval_seconds)))
        self._refresh = refresh
        self._interval = self._poll
        self._active_window = max(self._interval, int(active_window_seconds))
        self._dispatch_allowed = dispatch_allowed or (lambda: True)
        self._registry: dict[RegistryKey, float] = {}
        self._lock = threading.Lock()

    def register(self, market: str, ticker: str, analysis_date: str, scope: str) -> None:
        """Mark a bundle as actively requested so the loop keeps it warm."""
        with self._lock:
            self._registry[(market, ticker, analysis_date, scope)] = time.time()

    def active_keys(self) -> list[RegistryKey]:
        now = time.time()
        with self._lock:
            expired = [k for k, ts in self._registry.items() if now - ts > self._active_window]
            for key in expired:
                self._registry.pop(key, None)
            return list(self._registry.keys())

    def _on_started(self) -> None:
        logger.info(
            "context-service bundle refresher started (interval=%ss, active_window=%ss)",
            self._interval,
            self._active_window,
        )

    def _tick(self) -> None:
        if not self._dispatch_allowed():
            return
        for market, ticker, analysis_date, scope in self.active_keys():
            if self._stop.is_set():
                break
            if not self._dispatch_allowed():
                break
            try:
                self._refresh(market, ticker, analysis_date, scope)
            except Exception as exc:  # noqa: BLE001 - keep the loop alive
                logger.warning(
                    "context refresher rebuild failed for %s:%s:%s:%s: %s",
                    market,
                    ticker,
                    analysis_date,
                    scope,
                    exc,
                )


_REFRESHER: BundleRefresher | None = None


def get_refresher() -> BundleRefresher | None:
    return _REFRESHER


def set_refresher(refresher: BundleRefresher | None) -> None:
    global _REFRESHER
    _REFRESHER = refresher
