from fastapi.testclient import TestClient

import tradingagents.web.app as app_module


def test_web_runtime_exposes_standard_health_routes_and_legacy_alias() -> None:
    client = TestClient(app_module.app)

    assert client.get("/health/live").json()["status"] == "live"
    assert client.get("/health/ready").json()["status"] == "ready"
    assert client.get("/health").json() == {"status": "ok"}
