from __future__ import annotations

from .runtime_run_service_artifact_persist_support import (
    install_runtime_run_artifact_persist_fake,
)
from .runtime_run_service_checkpoint_clear_support import (
    install_runtime_run_checkpoint_clear_fake,
)


def install_runtime_run_artifact_fakes(monkeypatch, run, captured):
    install_runtime_run_artifact_persist_fake(monkeypatch, run, captured)
    return install_runtime_run_checkpoint_clear_fake(monkeypatch)
