"""Shared serialized-run fixture for runtime run-serialization regression slices."""

from __future__ import annotations

from .runtime_run_serialization_manager_support import (
    build_runtime_run_serialization_manager,
)
from .runtime_run_serialization_registration_support import (
    build_registered_run_serialization_payloads,
)
from .runtime_run_serialization_run_support import build_runtime_serialized_run


def build_serialized_run_payloads(tmp_path, monkeypatch):
    manager = build_runtime_run_serialization_manager(tmp_path, monkeypatch)
    run = build_runtime_serialized_run()
    return build_registered_run_serialization_payloads(manager, run)
