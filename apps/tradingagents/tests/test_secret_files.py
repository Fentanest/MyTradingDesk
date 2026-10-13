from __future__ import annotations

import os

import pytest

from tradingagents.secret_files import SecretFileError, load_owner_secret_files


def write_secret(root, name: str, value: str = "secret"):
    path = root / name
    path.write_text(value, encoding="utf-8")
    path.chmod(0o600)
    return path


def test_owner_secret_files_load_only_allowlisted_owner_files(tmp_path, monkeypatch):
    monkeypatch.delenv("OPENAI_API_KEY", raising=False)
    write_secret(tmp_path, "openai-api-key", "sk-file\n")
    loaded = load_owner_secret_files(tmp_path, required_files={"openai-api-key"})
    assert loaded == {"OPENAI_API_KEY": "sk-file"}
    assert os.environ["OPENAI_API_KEY"] == "sk-file"


def test_owner_secret_files_reject_symlink(tmp_path):
    root = tmp_path / "secrets"
    root.mkdir()
    target = write_secret(tmp_path, "target", "secret")
    (root / "openai-api-key").symlink_to(target)
    with pytest.raises(SecretFileError, match="safely"):
        load_owner_secret_files(root)


def test_owner_secret_files_reject_loose_permissions(tmp_path):
    path = write_secret(tmp_path, "openai-api-key")
    path.chmod(0o640)
    with pytest.raises(SecretFileError, match="0600"):
        load_owner_secret_files(tmp_path)


def test_owner_secret_files_reject_missing_required_file(tmp_path):
    with pytest.raises(SecretFileError, match="missing"):
        load_owner_secret_files(tmp_path, required_files={"openai-api-key"})
