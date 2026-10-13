from __future__ import annotations

import json

from .runtime_restore_requeue_dir_support import build_runtime_restore_requeue_run_dir
from .runtime_restore_requeue_payload_support import (
    build_runtime_restore_requeue_state_payload,
)


def seed_runtime_restore_requeue_state(results_root):
    run_dir = build_runtime_restore_requeue_run_dir(results_root)
    (run_dir / "run_state.json").write_text(
        json.dumps(build_runtime_restore_requeue_state_payload(), ensure_ascii=False),
        encoding="utf-8",
    )
