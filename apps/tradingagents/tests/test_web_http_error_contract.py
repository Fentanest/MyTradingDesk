from fastapi import FastAPI
from fastapi.testclient import TestClient
import pytest

import tradingagents.web.app as app_module
from tradingagents.web.http_errors import error_payload, install_error_handlers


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
def test_tradingagents_error_fixture_mapping(status: int, code: str) -> None:
    payload = error_payload(status, {"error": "fixture message"})
    assert payload["code"] == code
    assert payload["message"] == "fixture message"
    assert payload["details"] == {"error": "fixture message"}


def test_tradingagents_404_and_validation_errors_use_standard_envelope() -> None:
    client = TestClient(app_module.app)
    not_found = client.get("/does-not-exist")
    assert not_found.status_code == 404
    assert set(not_found.json()) == {"code", "message", "details"}
    assert not_found.json()["message"]

    validation = client.post("/api/runs", json={})
    assert validation.status_code == 422
    assert validation.json()["code"] == "validation_error"
    assert validation.json()["message"] == "request validation failed"
    assert isinstance(validation.json()["details"], list)


@pytest.mark.parametrize(
    "removed_field",
    ["provider_api_key", "opendart_api_key", "krx_openapi_key", "bok_ecos_api_key", "persist_env"],
)
def test_run_request_rejects_removed_credential_fields(removed_field: str) -> None:
    payload = {
        "ticker": "NVDA",
        "analysis_date": "2026-09-03",
        "llm_provider": "openai",
        "quick_model": "gpt-fast",
        "deep_model": "gpt-deep",
        removed_field: "must-not-enter-runtime",
    }
    response = TestClient(app_module.app).post("/api/runs", json=payload)
    assert response.status_code == 422
    assert response.json()["code"] == "validation_error"


def test_tradingagents_unhandled_exception_is_standardized() -> None:
    app = FastAPI()
    install_error_handlers(app)

    @app.get("/failure")
    def failure() -> None:
        raise RuntimeError("private failure")

    response = TestClient(app, raise_server_exceptions=False).get("/failure")
    assert response.status_code == 500
    assert response.json()["message"] == "internal server error"
