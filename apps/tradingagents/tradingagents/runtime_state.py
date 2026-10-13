"""Retired runtime credential state API.

``runtime_env.json`` is never read, written, or recreated.  Compatibility names
remain only so stale callers fail explicitly; silently keeping a writable shim
was rejected because it would restore the original plaintext persistence path.
"""

from __future__ import annotations

import os
from pathlib import Path
from typing import Mapping, Optional


RUNTIME_ENV_STATE_FILE = "runtime_env.json"

class RuntimeCredentialPersistenceDisabled(RuntimeError):
    """Raised when legacy code tries to persist a runtime credential."""


def tradingagents_state_dir() -> Path:
    configured = os.environ.get("TRADINGAGENTS_STATE_DIR", "").strip()
    if configured:
        return Path(configured).expanduser()
    data_root = os.environ.get("TRADINGAGENTS_DATA_ROOT", "").strip()
    if data_root:
        return Path(data_root).expanduser() / "state"
    return Path.home() / ".tradingagents" / "state"


def runtime_env_state_path() -> Path:
    return tradingagents_state_dir() / RUNTIME_ENV_STATE_FILE


def load_runtime_env_store() -> dict[str, str]:
    return {}


def persist_runtime_env_value(env_var: Optional[str], value: Optional[str]) -> Optional[Path]:
    if not env_var or not value:
        return None
    raise RuntimeCredentialPersistenceDisabled(
        "runtime credential persistence is disabled; provision an owner secret file"
    )


def persist_runtime_env_values(values: Mapping[str, Optional[str]]) -> Optional[Path]:
    if any(env_var and value for env_var, value in values.items()):
        raise RuntimeCredentialPersistenceDisabled(
            "runtime credential persistence is disabled; provision owner secret files"
        )
    return None


def apply_persisted_runtime_env(*, overwrite: bool = False) -> dict[str, str]:
    del overwrite
    return {}
