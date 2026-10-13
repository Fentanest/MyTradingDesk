from __future__ import annotations

import threading
import time
from typing import Any


class MemoryBundleCache:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._entries: dict[str, tuple[float, dict[str, Any]]] = {}

    def get(self, key: str, ttl_seconds: int) -> dict[str, Any] | None:
        now = time.time()
        with self._lock:
            entry = self._entries.get(key)
            if not entry:
                return None
            stored_at, payload = entry
            if now-stored_at > ttl_seconds:
                self._entries.pop(key, None)
                return None
            return payload

    def set(self, key: str, payload: dict[str, Any]) -> None:
        with self._lock:
            self._entries[key] = (time.time(), payload)


bundle_cache = MemoryBundleCache()

