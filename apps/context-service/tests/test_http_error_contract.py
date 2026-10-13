import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from service.http_errors import error_payload, install_error_handlers


@pytest.mark.parametrize(
    ("status", "code"),
    [
        (400, "invalid_request"),
        (404, "not_found"),
        (409, "conflict"),
        (422, "validation_error"),
        (500, "internal_error"),
    ],
)
def test_context_error_fixture_mapping(status: int, code: str) -> None:
    payload = error_payload(status, {"detail": "fixture message"})
    assert payload == {
        "code": code,
        "message": "fixture message",
        "details": {"detail": "fixture message"},
    }


def test_context_unhandled_exception_uses_nonempty_standard_envelope() -> None:
    app = FastAPI()
    install_error_handlers(app)

    @app.get("/failure")
    def failure() -> None:
        raise RuntimeError("private failure")

    response = TestClient(app, raise_server_exceptions=False).get("/failure")
    assert response.status_code == 500
    assert response.json() == {
        "code": "internal_error",
        "message": "internal server error",
        "details": {"type": "RuntimeError"},
    }
