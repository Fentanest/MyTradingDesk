from __future__ import annotations

from dataclasses import replace

from service import config as config_module
from service import storage


def patch_storage_settings(tmp_path, monkeypatch):
    base_settings = config_module.get_settings()
    patched_settings = replace(base_settings, data_root=str(tmp_path))
    monkeypatch.setattr(config_module, "get_settings", lambda: patched_settings)
    monkeypatch.setattr(storage, "get_settings", lambda: patched_settings)
