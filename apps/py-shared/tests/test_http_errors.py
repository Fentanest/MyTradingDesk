from __future__ import annotations

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from mtd_shared.http_errors import (
    HTTP_ERROR_CODES,
    _message_from_details,
    error_code,
    error_payload,
    error_response,
    install_error_handlers,
)
from pydantic import BaseModel


def test_http_error_codes_cover_all_contract_statuses() -> None:
    assert HTTP_ERROR_CODES == {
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
    for status, code in HTTP_ERROR_CODES.items():
        assert error_code(status) == code
    assert error_code(418) == "http_error"
    assert error_code(599) == "http_error"


@pytest.mark.parametrize(
    ("details", "status", "expected"),
    [
        ("  fixture message  ", 400, "fixture message"),
        ({"message": " from message "}, 400, "from message"),
        ({"detail": "from detail"}, 400, "from detail"),
        ({"error": "from error"}, 400, "from error"),
        ({"message": " ", "detail": "fallback"}, 400, "fallback"),
        ({}, 422, "request validation failed"),
        (None, 422, "request validation failed"),
        (None, 404, "Not Found"),
        ({}, 503, "Service Unavailable"),
        (None, 599, "HTTP 599"),
    ],
)
def test_message_from_details(details, status: int, expected: str) -> None:
    assert _message_from_details(details, status) == expected


def test_error_payload_and_error_response_contract() -> None:
    assert error_payload(404, {"error": "missing"}) == {
        "code": "not_found",
        "message": "missing",
        "details": {"error": "missing"},
    }
    assert error_payload(
        400, "detail", message="override", code="custom_code"
    ) == {
        "code": "custom_code",
        "message": "override",
        "details": "detail",
    }

    response = error_response(409, {"message": "already exists"})
    assert response.status_code == 409
    assert response.headers["content-type"].startswith("application/json")
    assert response.body.decode("utf-8") == (
        '{"code":"conflict","message":"already exists",'
        '"details":{"message":"already exists"}}'
    )


def test_install_error_handlers_normalizes_validation_http_and_unhandled() -> None:
    app = FastAPI()
    install_error_handlers(app)

    class Payload(BaseModel):
        value: int

    @app.post("/validate")
    def validate(payload: Payload) -> dict[str, bool]:
        return {"ok": True}

    @app.get("/failure")
    def failure() -> None:
        raise RuntimeError("private failure")

    client = TestClient(app, raise_server_exceptions=False)

    not_found = client.get("/does-not-exist")
    assert not_found.status_code == 404
    assert not_found.json() == {
        "code": "not_found",
        "message": "Not Found",
        "details": "Not Found",
    }

    validation = client.post("/validate", json={})
    assert validation.status_code == 422
    assert validation.json()["code"] == "validation_error"
    assert validation.json()["message"] == "request validation failed"
    assert isinstance(validation.json()["details"], list)

    unhandled = client.get("/failure")
    assert unhandled.status_code == 500
    assert unhandled.json() == {
        "code": "internal_error",
        "message": "internal server error",
        "details": {"type": "RuntimeError"},
    }
