from .web_app_reports_client_support import build_dummy_report_client


def test_report_artifact_exports(tmp_path, monkeypatch):
    client = build_dummy_report_client(
        tmp_path,
        monkeypatch,
        "# Sample Report\n\n**Rating**: BUY\n",
    )

    html = client.get("/api/runs/run-1/report/html")
    assert html.status_code == 200
    assert "<h1>Sample Report</h1>" in html.text
    assert "Rating" in html.text

    docx = client.get("/api/runs/run-1/report/docx")
    assert docx.status_code == 200
    assert (
        docx.headers["content-type"]
        == "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
    )
    assert docx.content == b"fake-docx"

    structured = client.get("/api/runs/run-1/report/structured")
    assert structured.status_code == 200
    assert structured.json()["trade_plan"]["entry_price"] == 81500.0
