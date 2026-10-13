from fastapi.testclient import TestClient

import tradingagents.web.app as app_module


def test_stocktwits_proxy_endpoint(monkeypatch):
    monkeypatch.setattr(
        app_module,
        "fetch_stocktwits_payload",
        lambda ticker: {"symbol": {"symbol": ticker}, "messages": [{"id": 1}]},
    )
    client = TestClient(app_module.app)

    response = client.get("/api/social/stocktwits/nvda")

    assert response.status_code == 200
    assert response.json()["symbol"]["symbol"] == "NVDA"
