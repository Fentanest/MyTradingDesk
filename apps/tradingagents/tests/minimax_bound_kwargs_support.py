"""MiniMax kwargs helper support."""

from __future__ import annotations


def get_bound_kwargs(runnable):
    first = runnable.steps[0] if hasattr(runnable, "steps") else runnable
    return getattr(first, "kwargs", {})
