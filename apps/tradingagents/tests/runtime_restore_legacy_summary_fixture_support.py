from __future__ import annotations

from .runtime_restore_legacy_manager_support import (
    build_runtime_restore_legacy_manager_factory,
)
from .runtime_restore_legacy_artifact_support import (
    seed_runtime_restore_legacy_artifacts,
)
from .runtime_restore_legacy_payload_support import write_runtime_restore_legacy_summary


def build_runtime_manager_with_legacy_summary(tmp_path, monkeypatch):
    results_root, manager_cls = build_runtime_restore_legacy_manager_factory(
        tmp_path, monkeypatch
    )
    run_dir, canonical_path = seed_runtime_restore_legacy_artifacts(results_root)
    write_runtime_restore_legacy_summary(run_dir)

    manager = manager_cls()
    return manager, canonical_path
