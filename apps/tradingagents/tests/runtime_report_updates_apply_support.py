from __future__ import annotations

from .runtime_report_updates_content_support import (
    apply_runtime_report_content_updates,
)
from .runtime_report_updates_status_support import apply_runtime_report_status_update


def apply_runtime_report_updates(manager, run):
    apply_runtime_report_content_updates(manager, run)
    apply_runtime_report_status_update(manager, run)
