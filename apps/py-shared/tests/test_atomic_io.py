from __future__ import annotations

import json
import os

from mtd_shared.atomic_io import (
    cache_path,
    fsync_directory,
    is_cache_stale,
    load_cached_json,
    save_cached_json,
    write_json_atomic,
)


def test_write_json_atomic_creates_parent_and_cleans_temp(tmp_path) -> None:
    target = tmp_path / "nested" / "state.json"
    write_json_atomic(
        target,
        {"ok": True},
        ensure_ascii=True,
        separators=(",", ":"),
    )
    assert target.read_text(encoding="utf-8") == '{"ok":true}'
    assert list(target.parent.glob("*.tmp")) == []


def test_write_json_atomic_calls_before_replace(tmp_path) -> None:
    target = tmp_path / "state.json"
    seen = []

    def before(path):
        seen.append(path.name.endswith(".tmp"))
        os.chmod(path, 0o640)

    write_json_atomic(target, {"a": 1}, before_replace=before)
    assert seen == [True]
    assert target.stat().st_mode & 0o777 == 0o640


def test_save_and_load_cached_json(tmp_path) -> None:
    target = cache_path(tmp_path / "raw", "corp_codes.json")
    assert target.parent.is_dir()
    save_cached_json(target, {"005930": {"corp": "00126380"}}, ensure_ascii=True)
    assert load_cached_json(target, default={}) == {
        "005930": {"corp": "00126380"}
    }
    assert load_cached_json(tmp_path / "missing.json", default={"d": 1}) == {
        "d": 1
    }


def test_load_cached_json_reports_errors(tmp_path) -> None:
    target = tmp_path / "bad.json"
    target.write_text("{not json", encoding="utf-8")
    errors = []
    assert load_cached_json(
        target, default={}, on_error=lambda exc: errors.append(type(exc).__name__)
    ) == {}
    assert len(errors) == 1


def test_is_cache_stale_and_fsync_directory(tmp_path) -> None:
    path = tmp_path / "cache.json"
    assert is_cache_stale(path) is True
    path.write_text(json.dumps({}), encoding="utf-8")
    assert is_cache_stale(path, refresh_days=1) is False
    old = 0
    os.utime(path, (old, old))
    assert is_cache_stale(path, refresh_days=1) is True
    fsync_directory(tmp_path)
