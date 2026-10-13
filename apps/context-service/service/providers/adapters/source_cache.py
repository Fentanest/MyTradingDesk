"""외부 원본 응답용 프로세스 전역 TTL + single-flight 캐시."""

from __future__ import annotations

from dataclasses import dataclass
import threading
import time
from typing import Any, Callable, Hashable


@dataclass
class _Entry:
    expires_at: float
    generation: int
    value: Any


class SingleFlightTTLCache:
    def __init__(self) -> None:
        self._condition = threading.Condition()
        self._entries: dict[Hashable, _Entry] = {}
        self._inflight: set[Hashable] = set()

    def get_or_load(
        self,
        key: Hashable,
        loader: Callable[[], Any],
        *,
        ttl_seconds: float,
        force_refresh: bool = False,
        value_ttl_seconds: Callable[[Any], float] | None = None,
    ) -> Any:
        observed_generation: int | None = None
        waited_for_fill = False
        while True:
            now = time.monotonic()
            with self._condition:
                entry = self._entries.get(key)
                if observed_generation is None:
                    observed_generation = entry.generation if entry else 0
                entry_is_fresh = entry is not None and now <= entry.expires_at
                joined_successful_fill = (
                    waited_for_fill
                    and entry is not None
                    and entry.generation > observed_generation
                )
                if entry_is_fresh and (not force_refresh or joined_successful_fill):
                    return entry.value
                if key not in self._inflight:
                    self._inflight.add(key)
                    break
                self._condition.wait()
                waited_for_fill = True

        try:
            value = loader()
        except BaseException:
            with self._condition:
                self._inflight.discard(key)
                self._condition.notify_all()
            raise

        with self._condition:
            effective_ttl = (
                value_ttl_seconds(value)
                if value_ttl_seconds is not None
                else ttl_seconds
            )
            if effective_ttl > 0:
                previous = self._entries.get(key)
                generation = (previous.generation if previous else 0) + 1
                self._entries[key] = _Entry(
                    expires_at=time.monotonic() + effective_ttl,
                    generation=generation,
                    value=value,
                )
            else:
                self._entries.pop(key, None)
            self._inflight.discard(key)
            self._condition.notify_all()
        return value

    def clear(self) -> None:
        with self._condition:
            self._entries.clear()
            self._condition.notify_all()


source_response_cache = SingleFlightTTLCache()
