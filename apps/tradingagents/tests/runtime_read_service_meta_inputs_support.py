from __future__ import annotations

from .runtime_read_service_meta_provider_inputs_support import (
    build_runtime_meta_provider_inputs,
)
from .runtime_read_service_meta_ui_inputs_support import (
    build_runtime_meta_ui_inputs,
)


def build_runtime_meta_inputs():
    return {
        **build_runtime_meta_provider_inputs(),
        **build_runtime_meta_ui_inputs(),
    }
