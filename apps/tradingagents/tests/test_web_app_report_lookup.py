from .web_app_reports_client_support import build_dummy_report_client


def test_report_lookup_endpoint(tmp_path, monkeypatch):
    client = build_dummy_report_client(
        tmp_path,
        monkeypatch,
        "# Sample Report\n\n**Rating**: BUY\n",
    )

    response = client.get("/api/reports/lookup", params={"ticker": "005930"})
    assert response.status_code == 200
    assert response.json()["count"] == 1
