"""Track 12 FastAPI non-2xx envelope adapter; 200 domain payloads are excluded."""

from __future__ import annotations

from mtd_shared.http_errors import (
    HTTP_ERROR_CODES,
    _message_from_details,
    error_code,
    error_payload,
    error_response,
    install_error_handlers,
)

__all__ = [
    "HTTP_ERROR_CODES",
    "_message_from_details",
    "error_code",
    "error_payload",
    "error_response",
    "install_error_handlers",
]
