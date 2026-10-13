from __future__ import annotations

from .runtime_query_serialize_calls_support import build_runtime_query_serialize_calls
from .runtime_query_serialize_fn_support import build_runtime_query_fake_serialize


def build_runtime_query_serializer():
    calls = build_runtime_query_serialize_calls()
    return calls, build_runtime_query_fake_serialize(calls)
