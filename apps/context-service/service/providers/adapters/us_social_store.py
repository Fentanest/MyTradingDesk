"""Append-only observations of US social posts, filtered by publication time."""

from __future__ import annotations

import fcntl
import hashlib
import json
import os
import threading
from datetime import UTC, date, datetime, time
from pathlib import Path
from typing import Literal
from urllib.parse import quote

from ...config import get_settings
from ...scope_profiles import parse_nonnegative_int

DEFAULT_SOCIAL_LOOKBACK_DAYS = 7
type SocialSource = Literal["reddit", "stocktwits"]
_lock = threading.Lock()
_REDDIT_METRICS = ("score", "num_comments")


def parse_published_timestamp(value: object) -> float | None:
    if not isinstance(value, str):
        return None
    try:
        parsed = datetime.fromisoformat(value.strip())
        return parsed.timestamp() if parsed.tzinfo is not None else None
    except (ValueError, OverflowError, OSError):
        return None


def publication_epoch(value: object) -> float | None:
    if type(value) not in (float, int):
        return None
    try:
        datetime.fromtimestamp(value, UTC)
        return float(value)
    except (ValueError, OverflowError, OSError):
        return None


def _utc_iso(value: datetime) -> str:
    return value.isoformat().replace("+00:00", "Z")


def publication_window(
    source: SocialSource, analysis_date: date, look_back_days: int | None
) -> tuple[date, float, float]:
    if look_back_days is None:
        shared_days = parse_nonnegative_int(
            os.getenv("CONTEXT_SERVICE_SOCIAL_LOOKBACK_DAYS"), DEFAULT_SOCIAL_LOOKBACK_DAYS,
        )
        look_back_days = parse_nonnegative_int(
            os.getenv(f"CONTEXT_SERVICE_{source.upper()}_LOOKBACK_DAYS"), shared_days,
        )
    start = date.fromordinal(max(1, analysis_date.toordinal() - max(0, int(look_back_days))))
    lower = datetime.combine(start, time.min, UTC).timestamp()
    upper = datetime.combine(analysis_date, time.min, UTC).timestamp() + 86_400
    return start, lower, upper


def _history_path(source: SocialSource, symbol: str) -> Path:
    return Path(get_settings().data_root) / "social-history" / source / f"{quote(symbol, safe='')}.jsonl"


def _open_lock(path: Path) -> int:
    return os.open(path.with_suffix(".lock"), os.O_CREAT | os.O_NOFOLLOW | os.O_RDWR, 0o600)


def _record_id(post: dict, created: float) -> str:
    if post.get("record_id"):
        return str(post["record_id"])
    # Older/partial provider responses can omit the ID. Keep their timestamped
    # content using fields that are independent of current score and comments.
    identity = [created, post.get("subreddit"), post.get("title"), post.get("user"), post.get("body")]
    return "derived:" + hashlib.sha256(json.dumps(identity).encode()).hexdigest()


def _merge_record(existing: dict, incoming: dict) -> dict:
    if existing["source"] != "reddit":
        return existing
    added = {
        key: incoming[key]
        for key in _REDDIT_METRICS
        if existing.get(key) is None and incoming.get(key) is not None
    }
    if not added:
        return existing
    return {
        **existing,
        **added,
        "collection_mode": incoming.get("collection_mode", existing.get("collection_mode")),
        "collected_at": incoming["collected_at"],
    }


def _read_records(path: Path, source: SocialSource, symbol: str) -> tuple[dict[str, dict], bool]:
    records: dict[str, dict] = {}
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    except FileNotFoundError:
        return records, False

    needs_newline = False
    with os.fdopen(fd, "rb") as file:
        for line in file:
            needs_newline = not line.endswith(b"\n")
            try:
                record = json.loads(line)
            except ValueError:
                continue
            if not isinstance(record, dict):
                continue
            record_id = record.get("record_id")
            created = publication_epoch(record.get("created_utc"))
            if (
                record.get("schema_version") != 1
                or record.get("source") != source
                or record.get("symbol") != symbol
                or not isinstance(record_id, str)
                or not record_id
                or created is None
                or not isinstance(record.get("collected_at"), str)
                or not isinstance(record.get("published_at"), str)
                or (source == "stocktwits" and not isinstance(record.get("body"), str))
            ):
                continue
            record["published_at"] = _utc_iso(datetime.fromtimestamp(created, UTC))
            if record_id in records:
                records[record_id] = _merge_record(records[record_id], record)
            else:
                records[record_id] = record
    return records, needs_newline


def append_records(source: SocialSource, symbol: str, posts: list[dict]) -> None:
    collected = _utc_iso(datetime.now(UTC))
    records = []
    for post in posts:
        created = publication_epoch(post.get("created_utc"))
        if created is not None:
            records.append({
                **post,
                "schema_version": 1,
                "source": source,
                "symbol": symbol,
                "record_id": _record_id(post, created),
                "created_utc": created,
                "published_at": _utc_iso(datetime.fromtimestamp(created, UTC)),
                "collected_at": collected,
            })
    if not records:
        return

    path = _history_path(source, symbol)
    path.parent.mkdir(parents=True, exist_ok=True)
    with _lock, os.fdopen(_open_lock(path), "rb") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        existing, needs_newline = _read_records(path, source, symbol)
        new_records = []
        for record in records:
            record_id = record["record_id"]
            if record_id in existing:
                merged = _merge_record(existing[record_id], record)
                if merged is existing[record_id]:
                    continue
                record = merged
            new_records.append(record)
            existing[record_id] = record
        if not new_records:
            return

        fd = os.open(path, os.O_CREAT | os.O_APPEND | os.O_WRONLY | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd, "ab") as file:
            if needs_newline:
                file.write(b"\n")
            for record in new_records:
                file.write(json.dumps(record, ensure_ascii=True, allow_nan=False).encode() + b"\n")
            file.flush()
            os.fsync(file.fileno())


def read_window(source: SocialSource, symbol: str, lower: float, upper: float) -> list[dict]:
    path = _history_path(source, symbol)
    try:
        lock_fd = _open_lock(path)
    except FileNotFoundError:
        return []
    with _lock, os.fdopen(lock_fd, "rb") as lock:
        fcntl.flock(lock, fcntl.LOCK_SH)
        records, _ = _read_records(path, source, symbol)
    return sorted(
        (record for record in records.values() if lower <= record["created_utc"] < upper),
        key=lambda record: record["created_utc"],
        reverse=True,
    )
