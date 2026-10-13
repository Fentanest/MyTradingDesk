from __future__ import annotations

from .runtime_read_service_meta_env_support import seed_runtime_meta_env
from .runtime_read_service_meta_queue_support import build_runtime_meta_queue


def build_runtime_meta_state(monkeypatch, *, queue_items: list[str] | None = None):
    seed_runtime_meta_env(monkeypatch)
    return build_runtime_meta_queue(queue_items=queue_items)
