"""Startup-only credential files for each TradingAgents process owner.

Only the exact filenames below may enter the process.  Files are read with
``O_NOFOLLOW`` and must be owner-only regular files; accepting a whole ``.env``
or a writable runtime credential store was rejected because either broadens the
service's credential surface or recreates plaintext credentials after startup.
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


def _required_filenames(raw: str) -> set[str]:
    return parse_required_filenames(raw, CREDENTIAL_FILE_ALLOWLIST)


def load_owner_secret_files(
    directory: str | Path | None = None,
    *,
    required_files: set[str] | None = None,
) -> dict[str, str]:
    """Load a configured mount once, rejecting links, loose modes, and misses."""

    return _load_owner_secret_files(
        directory,
        allowlist=CREDENTIAL_FILE_ALLOWLIST,
        dir_env_var="TRADINGAGENTS_CREDENTIALS_DIR",
        required_env_var="TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES",
        required_files=required_files,
    )


__all__ = [
    "CREDENTIAL_FILE_ALLOWLIST",
    "SecretFileError",
    "load_owner_secret_files",
]
