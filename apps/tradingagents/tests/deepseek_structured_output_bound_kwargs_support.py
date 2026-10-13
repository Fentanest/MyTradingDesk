"""DeepSeek structured-output kwargs helpers."""

from __future__ import annotations


def bound_kwargs(runnable):
    first = runnable.steps[0] if hasattr(runnable, "steps") else runnable
    return getattr(first, "kwargs", {})
