from .web_app_reports_client_support import build_dummy_report_client


def test_web_app_clear_checkpoints_endpoint(tmp_path, monkeypatch):
    client = build_dummy_report_client(
        tmp_path,
        monkeypatch,
        "# Sample Report\n",
    )

    response = client.post("/api/checkpoints/clear")
    assert response.status_code == 200
    assert response.json() == {"cleared": 3}
