"""BL-4 context-service owner credential startup 경계 회귀.

결론은 exact six-file allowlist와 fail-closed 파일 검증이다. 값 기반 provider 호출이나
실제 외부망 검증은 credential 경계 테스트가 아니므로 기각한다.
"""

from __future__ import annotations

import os

import pytest
from service.secret_files import SecretFileError, load_owner_secret_files


def write_secret(root, name: str, value: str = "secret"):
    path = root / name
    path.write_text(value, encoding="utf-8")
    path.chmod(0o600)
    return path


def test_owner_secret_files_load_only_allowlisted_owner_files(tmp_path, monkeypatch):
    monkeypatch.delenv("FINNHUB_API_KEY", raising=False)
    write_secret(tmp_path, "finnhub-api-key", "file-value\n")
    loaded = load_owner_secret_files(tmp_path, required_files={"finnhub-api-key"})
    assert loaded == {"FINNHUB_API_KEY": "file-value"}
    assert os.environ["FINNHUB_API_KEY"] == "file-value"


def test_owner_secret_files_allowlist_is_exact_static_consumer_set():
    from service.secret_files import CREDENTIAL_FILE_ALLOWLIST

    assert CREDENTIAL_FILE_ALLOWLIST == {
        "bok-ecos-api-key": "BOK_ECOS_API_KEY",
        "finnhub-api-key": "FINNHUB_API_KEY",
        "fred-api-key": "FRED_API_KEY",
        "krx-openapi-key": "KRX_OPENAPI_KEY",
        "opendart-api-key": "OPENDART_API_KEY",
        "sec-api-user-agent": "SEC_API_USER_AGENT",
    }


def test_owner_secret_files_reject_symlink(tmp_path):
    root = tmp_path / "secrets"
    root.mkdir()
    target = write_secret(tmp_path, "target")
    (root / "finnhub-api-key").symlink_to(target)
    with pytest.raises(SecretFileError, match="safely"):
        load_owner_secret_files(root)


def test_owner_secret_files_reject_loose_permissions(tmp_path):
    path = write_secret(tmp_path, "finnhub-api-key")
    path.chmod(0o640)
    with pytest.raises(SecretFileError, match="0600"):
        load_owner_secret_files(tmp_path)


def test_owner_secret_files_reject_missing_required_file(tmp_path):
    with pytest.raises(SecretFileError, match="missing"):
        load_owner_secret_files(tmp_path, required_files={"finnhub-api-key"})


def test_owner_secret_files_reject_unallowlisted_file(tmp_path):
    write_secret(tmp_path, "unrelated-broker-password")
    with pytest.raises(SecretFileError, match="unallowlisted"):
        load_owner_secret_files(tmp_path)
