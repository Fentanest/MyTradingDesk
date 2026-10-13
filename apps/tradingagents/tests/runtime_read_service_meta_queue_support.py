from __future__ import annotations

from collections import deque
import threading


def build_runtime_meta_queue(*, queue_items: list[str] | None = None):
    lock = threading.Lock()
    queue = deque(queue_items or [])
    return lock, queue
