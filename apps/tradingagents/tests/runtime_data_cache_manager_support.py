from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG


def configure_runtime_data_cache_dir(tmp_path, monkeypatch):
    cache_dir = tmp_path / "cache"
    monkeypatch.setitem(DEFAULT_CONFIG, "data_cache_dir", str(cache_dir))
    return cache_dir
