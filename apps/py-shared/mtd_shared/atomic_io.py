"""Pure stdlib local atomic JSON and TTL file-cache utilities."""

from __future__ import annotations

import json
import os
import time
from collections.abc import Callable
from datetime import datetime
from pathlib import Path
from typing import Any


def fsync_directory(directory: Path) -> None:
    """Flush directory entries to durable storage."""
    descriptor = os.open(directory, os.O_RDONLY)
    try:
        os.fsync(descriptor)
    finally:
        os.close(descriptor)


def write_json_atomic(
    path: Path,
    payload: Any,
    *,
    ensure_ascii: bool = True,
    separators: tuple[str, str] | None = None,
    indent: int | None = None,
    sort_keys: bool = False,
    before_replace: Callable[[Path], None] | None = None,
) -> None:
    """Write JSON atomically through a sibling temp file and ``os.replace``."""
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(
        f".{path.name}.{os.getpid()}.{time.time_ns()}.tmp"
    )
    try:
        with temporary.open("x", encoding="utf-8") as handle:
            json.dump(
                payload,
                handle,
                ensure_ascii=ensure_ascii,
                separators=separators,
                indent=indent,
                sort_keys=sort_keys,
            )
            handle.flush()
            os.fsync(handle.fileno())
        if before_replace is not None:
            before_replace(temporary)
        os.replace(temporary, path)
        fsync_directory(path.parent)
    finally:
        temporary.unlink(missing_ok=True)


def is_cache_stale(path: Path, refresh_days: int = 1) -> bool:
    """Whether a cache file is absent or older than ``refresh_days`` days."""
    if not path.exists():
        return True
    try:
        modified = datetime.fromtimestamp(path.stat().st_mtime)
    except Exception:
        return True
    return (datetime.now() - modified).days >= refresh_days


def cache_path(base_dir: Path, *parts: str, mkdir: bool = True) -> Path:
    """Build a cache file path under ``base_dir``, creating its parent."""
    path = base_dir.joinpath(*parts)
    if mkdir:
        path.parent.mkdir(parents=True, exist_ok=True)
    return path


def load_cached_json(
    path: Path,
    *,
    default: Any = None,
    on_error: Callable[[Exception], None] | None = None,
) -> Any:
    """Load JSON from ``path``, returning ``default`` on absence/errors."""
    if not path.exists():
        return default
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:
        if on_error is not None:
            on_error(exc)
        return default


def save_cached_json(
    path: Path,
    payload: Any,
    *,
    ensure_ascii: bool = True,
    separators: tuple[str, str] | None = None,
    indent: int | None = None,
    sort_keys: bool = False,
    before_replace: Callable[[Path], None] | None = None,
) -> None:
    """Atomically persist a JSON cache payload."""
    write_json_atomic(
        path,
        payload,
        ensure_ascii=ensure_ascii,
        separators=separators,
        indent=indent,
        sort_keys=sort_keys,
        before_replace=before_replace,
    )


__all__ = [
    "cache_path",
    "fsync_directory",
    "is_cache_stale",
    "load_cached_json",
    "save_cached_json",
    "write_json_atomic",
]
