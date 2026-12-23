"""Startup-only credential files for the context-service process owner.

BL-4 결론: 정적 import graph가 소비하는 여섯 credential만 exact filename
allowlist로 읽는다. 관측 원장에 아직 보이지 않은 BOK/FRED/KRX를 미사용으로 간주하거나
루트 ``.env`` 전체를 유지하는 안은 각각 false-negative와 과도한 노출 때문에 기각한다.
"""

from __future__ import annotations

from collections.abc import Mapping
from pathlib import Path

from mtd_shared.secret_files import (
    SecretFileError,
    parse_required_filenames,
)
from mtd_shared.secret_files import (
    load_owner_secret_files as _load_owner_secret_files,
)

CREDENTIAL_FILE_ALLOWLIST: Mapping[str, str] = {
    "bok-ecos-api-key": "BOK_ECOS_API_KEY",
    "finnhub-api-key": "FINNHUB_API_KEY",
    "fred-api-key": "FRED_API_KEY",
    "krx-openapi-key": "KRX_OPENAPI_KEY",
    "opendart-api-key": "OPENDART_API_KEY",
    "sec-api-user-agent": "SEC_API_USER_AGENT",
}


def _required_filenames(raw: str) -> set[str]:
    return parse_required_filenames(raw, CREDENTIAL_FILE_ALLOWLIST)


def load_owner_secret_files(
    directory: str | Path | None = None,
    *,
    required_files: set[str] | None = None,
) -> dict[str, str]:
    """Load the configured owner mount, rejecting links, loose modes, and misses."""

    return _load_owner_secret_files(
        directory,
        allowlist=CREDENTIAL_FILE_ALLOWLIST,
        dir_env_var="CONTEXT_SERVICE_CREDENTIALS_DIR",
        required_env_var="CONTEXT_SERVICE_REQUIRED_CREDENTIAL_FILES",
        required_files=required_files,
    )


__all__ = [
    "CREDENTIAL_FILE_ALLOWLIST",
    "SecretFileError",
    "load_owner_secret_files",
]
