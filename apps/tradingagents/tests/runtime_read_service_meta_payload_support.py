from __future__ import annotations

from tradingagents.web.runtime_read_service import get_runtime_meta

from .runtime_read_service_meta_inputs_support import build_runtime_meta_inputs


def build_runtime_meta_payload(lock, queue) -> dict:
    return get_runtime_meta(
        lock,
        queue,
        **build_runtime_meta_inputs(),
    )
