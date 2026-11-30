"""요구 11(복원): 소유자 자격증명 파일 허용 목록은 정확히 승인된 소비자 집합이다.
원문: d402fbb9^ test_owner_secret_files_allowlist_is_exact_static_consumer_set (값 단언).
허용 목록이 넓어지면 무관한 자격증명 파일이 서비스 환경으로 올라간다.
"""
import os

import pytest

from service.secret_files import (
    CREDENTIAL_FILE_ALLOWLIST,
    SecretFileError,
    load_owner_secret_files,
)


def test_owner_secret_files_allowlist_is_exact_static_consumer_set():
    assert dict(CREDENTIAL_FILE_ALLOWLIST) == {
        "bok-ecos-api-key": "BOK_ECOS_API_KEY",
        "finnhub-api-key": "FINNHUB_API_KEY",
        "fred-api-key": "FRED_API_KEY",
        "krx-openapi-key": "KRX_OPENAPI_KEY",
        "opendart-api-key": "OPENDART_API_KEY",
        "sec-api-user-agent": "SEC_API_USER_AGENT",
    }


def test_unlisted_credential_file_never_reaches_environment(tmp_path):
    path = tmp_path / "toss-secret-key"
    path.write_text("secret-value")
    path.chmod(0o600)
    before = dict(os.environ)
    with pytest.raises(SecretFileError, match="unallowlisted"):
        load_owner_secret_files(tmp_path)
    assert "secret-value" not in os.environ.values() and dict(os.environ) == before
