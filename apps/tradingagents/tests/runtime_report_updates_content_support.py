from __future__ import annotations

from .runtime_report_updates_individual_support import (
    apply_runtime_individual_report_update,
)
from .runtime_report_updates_section_support import apply_runtime_report_section_update


def apply_runtime_report_content_updates(manager, run):
    apply_runtime_report_section_update(manager, run)
    apply_runtime_individual_report_update(manager, run)
