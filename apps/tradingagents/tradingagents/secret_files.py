"""Startup-only credential files for each TradingAgents process owner.

Only the exact filenames below may enter the process.  Files are read with
``O_NOFOLLOW`` and must be owner-only regular files; accepting a whole ``.env``
or a writable runtime credential store was rejected because either broadens the
service's credential surface or recreates plaintext credentials after startup.
"""

from __future__ import annotations

import os
from pathlib import Path
import stat
from typing import Mapping


CREDENTIAL_FILE_ALLOWLIST: Mapping[str, str] = {
    "alpha-vantage-api-key": "ALPHA_VANTAGE_API_KEY",
    "anthropic-api-key": "ANTHROPIC_API_KEY",
    "aws-bearer-token-bedrock": "AWS_BEARER_TOKEN_BEDROCK",
    "azure-openai-api-key": "AZURE_OPENAI_API_KEY",
    "bok-ecos-api-key": "BOK_ECOS_API_KEY",
    "dashscope-api-key": "DASHSCOPE_API_KEY",
    "dashscope-cn-api-key": "DASHSCOPE_CN_API_KEY",
    "deepseek-api-key": "DEEPSEEK_API_KEY",
    "finnhub-api-key": "FINNHUB_API_KEY",
    "fred-api-key": "FRED_API_KEY",
    "google-api-key": "GOOGLE_API_KEY",
    "groq-api-key": "GROQ_API_KEY",
    "krx-openapi-key": "KRX_OPENAPI_KEY",
    "minimax-api-key": "MINIMAX_API_KEY",
    "minimax-cn-api-key": "MINIMAX_CN_API_KEY",
    "mistral-api-key": "MISTRAL_API_KEY",
    "moonshot-api-key": "MOONSHOT_API_KEY",
    "nvidia-api-key": "NVIDIA_API_KEY",
    "openai-api-key": "OPENAI_API_KEY",
    "openai-compatible-api-key": "OPENAI_COMPATIBLE_API_KEY",
    "opendart-api-key": "OPENDART_API_KEY",
    "openrouter-api-key": "OPENROUTER_API_KEY",
    "reddit-client-id": "REDDIT_CLIENT_ID",
    "reddit-client-secret": "REDDIT_CLIENT_SECRET",
    "reddit-user-agent": "REDDIT_USER_AGENT",
    "sec-api-user-agent": "SEC_API_USER_AGENT",
    "xai-api-key": "XAI_API_KEY",
    "zhipu-api-key": "ZHIPU_API_KEY",
    "zhipu-cn-api-key": "ZHIPU_CN_API_KEY",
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
    """Load a configured mount once, rejecting links, loose modes, and misses."""

    configured = (
        directory
        if directory is not None
        else os.environ.get("TRADINGAGENTS_CREDENTIALS_DIR", "").strip()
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
            os.environ.get("TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES", "")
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
