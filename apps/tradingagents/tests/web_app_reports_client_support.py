from pathlib import Path

from fastapi.testclient import TestClient

import tradingagents.web.app as app_module

from .web_app_reports_artifact_fixture_support import seed_web_app_report_artifacts
from .web_app_reports_manager_support import DummyManager


def build_dummy_report_client(tmp_path: Path, monkeypatch, markdown_body: str):
    markdown_path, docx_path = seed_web_app_report_artifacts(tmp_path, markdown_body)
    monkeypatch.setattr(app_module, "manager", DummyManager(markdown_path, docx_path))
    return TestClient(app_module.app)
