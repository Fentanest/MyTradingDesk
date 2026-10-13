"""Startup-only credential files for the context-service process owner.

BL-4 결론: 정적 import graph가 소비하는 여섯 credential만 exact filename
allowlist로 읽는다. 관측 원장에 아직 보이지 않은 BOK/FRED/KRX를 미사용으로 간주하거나
루트 ``.env`` 전체를 유지하는 안은 각각 false-negative와 과도한 노출 때문에 기각한다.
"""

from __future__ import annotations

import os
import stat
from collections.abc import Mapping
from pathlib import Path

CREDENTIAL_FILE_ALLOWLIST: Mapping[str, str] = {
    "bok-ecos-api-key": "BOK_ECOS_API_KEY",
    "finnhub-api-key": "FINNHUB_API_KEY",
    "fred-api-key": "FRED_API_KEY",
    "krx-openapi-key": "KRX_OPENAPI_KEY",
    "opendart-api-key": "OPENDART_API_KEY",
    "sec-api-user-agent": "SEC_API_USER_AGENT",
}


class SecretFileError(RuntimeError):
    """The mounted credential directory violates the startup contract."""


def _required_filenames(raw: str) -> set[str]:
    names = {item.strip() for item in raw.split(",") if item.strip()}
    unknown = names.difference(CREDENTIAL_FILE_ALLOWLIST)
    if unknown:
        raise SecretFileError(
            f"credential filename is not allowlisted: {sorted(unknown)!r}"
        )
    return names


def load_owner_secret_files(
    directory: str | Path | None = None,
    *,
    required_files: set[str] | None = None,
) -> dict[str, str]:
    """Load the configured owner mount, rejecting links, loose modes, and misses."""

    configured = (
        directory
        if directory is not None
        else os.environ.get("CONTEXT_SERVICE_CREDENTIALS_DIR", "").strip()
    )
    if not configured:
        return {}
    root = Path(configured)
    try:
        root_stat = root.lstat()
    except FileNotFoundError as exc:
        raise SecretFileError(f"credential directory is missing: {root}") from exc
    if stat.S_ISLNK(root_stat.st_mode) or not stat.S_ISDIR(root_stat.st_mode):
        raise SecretFileError(f"credential directory is not a real directory: {root}")

    required = required_files
    if required is None:
        required = _required_filenames(
            os.environ.get("CONTEXT_SERVICE_REQUIRED_CREDENTIAL_FILES", "")
        )
    else:
        unknown = required.difference(CREDENTIAL_FILE_ALLOWLIST)
        if unknown:
            raise SecretFileError(
                f"credential filename is not allowlisted: {sorted(unknown)!r}"
            )

    present = {entry.name for entry in root.iterdir()}
    unknown = present.difference(CREDENTIAL_FILE_ALLOWLIST)
    if unknown:
        raise SecretFileError(
            f"credential directory contains an unallowlisted filename: {sorted(unknown)!r}"
        )
    missing = required.difference(present)
    if missing:
        raise SecretFileError(
            f"required credential file is missing: {sorted(missing)!r}"
        )

    loaded: dict[str, str] = {}
    directory_fd = os.open(root, os.O_RDONLY | getattr(os, "O_DIRECTORY", 0))
    try:
        for filename in sorted(present):
            flags = (
                os.O_RDONLY | getattr(os, "O_CLOEXEC", 0) | getattr(os, "O_NOFOLLOW", 0)
            )
            try:
                file_fd = os.open(filename, flags, dir_fd=directory_fd)
            except OSError as exc:
                raise SecretFileError(
                    f"credential file cannot be opened safely: {filename}"
                ) from exc
            try:
                file_stat = os.fstat(file_fd)
                if not stat.S_ISREG(file_stat.st_mode):
                    raise SecretFileError(f"credential file is not regular: {filename}")
                if stat.S_IMODE(file_stat.st_mode) != 0o600:
                    raise SecretFileError(
                        f"credential file mode must be 0600: {filename}"
                    )
                value = os.read(file_fd, 65_537)
                if len(value) > 65_536:
                    raise SecretFileError(f"credential file is too large: {filename}")
                try:
                    decoded = value.decode("utf-8").rstrip("\r\n")
                except UnicodeDecodeError as exc:
                    raise SecretFileError(
                        f"credential file is not UTF-8: {filename}"
                    ) from exc
                if not decoded:
                    raise SecretFileError(f"credential file is empty: {filename}")
                env_var = CREDENTIAL_FILE_ALLOWLIST[filename]
                os.environ[env_var] = decoded
                loaded[env_var] = decoded
            finally:
                os.close(file_fd)
    finally:
        os.close(directory_fd)
    return loaded
