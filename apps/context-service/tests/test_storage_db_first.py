from __future__ import annotations

import importlib
from pathlib import Path


def test_store_bundle_skips_file_rewrite_when_db_payload_unchanged(monkeypatch, tmp_path: Path):
    monkeypatch.setenv("CONTEXT_SERVICE_DATA_ROOT", str(tmp_path))
    from service import config

    config.get_settings.cache_clear()
    from service import storage

    storage = importlib.reload(storage)
    monkeypatch.setattr(storage.db, "store_bundle", lambda _bundle: False)

    result = storage.store_bundle(
        {
            "market": "kr",
            "ticker": "005930",
            "analysis_date": "2026-06-15",
            "scope": "company_overview",
            "generated_at": "2026-06-15T00:00:00Z",
            "panels": {"company_overview": {"meta": {"company_profile": {"ticker": "005930"}}}},
        }
    )

    assert result is False
    assert not (tmp_path / "bundles" / "kr" / "005930").exists()
