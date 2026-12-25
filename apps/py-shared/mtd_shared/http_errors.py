"""Track 12 FastAPI non-2xx envelope adapter; 200 domain payloads are excluded."""

from __future__ import annotations

from collections.abc import Callable
from http import HTTPStatus
from typing import Any

from fastapi import FastAPI
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from starlette.exceptions import HTTPException as StarletteHTTPException

HTTP_ERROR_CODES = {
    400: "invalid_request",
    401: "unauthorized",
    403: "forbidden",
    404: "not_found",
    405: "method_not_allowed",
    409: "conflict",
    422: "validation_error",
    429: "rate_limited",
    500: "internal_error",
    502: "upstream_error",
    503: "service_unavailable",
    504: "upstream_timeout",
}


def error_code(status: int) -> str:
    return HTTP_ERROR_CODES.get(status, "http_error")


def _default_status_message(status: int) -> str:
    if status == 422:
        return "request validation failed"
    try:
        return HTTPStatus(status).phrase
    except ValueError:
        return f"HTTP {status}"


def _message_from_details(
    details: Any,
    status: int,
    *,
    default_message_resolver: Callable[[int], str] | None = None,
) -> str:
    if isinstance(details, str) and details.strip():
        return details.strip()
    if isinstance(details, dict):
        for key in ("message", "detail", "error"):
            value = details.get(key)
            if isinstance(value, str) and value.strip():
                return value.strip()
    resolver = default_message_resolver or _default_status_message
    return resolver(status)


def error_payload(
    status: int,
    details: Any = None,
    *,
    message: str | None = None,
    code: str | None = None,
    default_message_resolver: Callable[[int], str] | None = None,
) -> dict[str, Any]:
    return {
        "code": code or error_code(status),
        "message": message
        or _message_from_details(
            details,
            status,
            default_message_resolver=default_message_resolver,
        ),
        "details": details,
    }


def error_response(
    status: int,
    details: Any = None,
    *,
    message: str | None = None,
    code: str | None = None,
    default_message_resolver: Callable[[int], str] | None = None,
) -> JSONResponse:
    return JSONResponse(
        status_code=status,
        content=error_payload(
            status,
            details,
            message=message,
            code=code,
            default_message_resolver=default_message_resolver,
        ),
    )


def install_error_handlers(
    app: FastAPI,
    *,
    validation_details_fn: Callable[[list[dict[str, Any]]], Any] | None = None,
    validation_message_fn: Callable[[Any], str] | None = None,
    on_validation_error: Callable[[Any], None] | None = None,
    unhandled_message: str = "internal server error",
) -> None:
    @app.exception_handler(RequestValidationError)
    async def validation_error_handler(_, exc: RequestValidationError) -> JSONResponse:
        details = (
            validation_details_fn(exc.errors())
            if validation_details_fn is not None
            else exc.errors()
        )
        if on_validation_error is not None:
            on_validation_error(details)
        message = (
            validation_message_fn(details)
            if validation_message_fn is not None
            else None
        )
        return error_response(422, details, message=message)

    @app.exception_handler(StarletteHTTPException)
    async def http_error_handler(_, exc: StarletteHTTPException) -> JSONResponse:
        return error_response(exc.status_code, exc.detail)

    @app.exception_handler(Exception)
    async def unhandled_error_handler(_, exc: Exception) -> JSONResponse:
        return error_response(
            500,
            {"type": type(exc).__name__},
            message=unhandled_message,
        )
