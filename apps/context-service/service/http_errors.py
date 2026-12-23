"""Track 12 HTTP error envelope adapter.

Only HTTP non-2xx responses are normalized. Domain-level 200 payloads remain
untouched; treating them as transport errors was rejected because callers use
their in-band status as a separate contract.
"""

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
