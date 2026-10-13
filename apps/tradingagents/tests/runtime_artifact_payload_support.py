from __future__ import annotations

from .runtime_artifact_final_state_support import build_runtime_artifact_final_state
from .runtime_artifact_metadata_support import build_runtime_artifact_metadata

def build_runtime_artifact_payload():
    return {
        "final_state": build_runtime_artifact_final_state(),
        **build_runtime_artifact_metadata(),
    }
