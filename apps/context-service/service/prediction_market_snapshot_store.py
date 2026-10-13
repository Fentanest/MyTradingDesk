"""Prediction-market dual-venue 일별 불변 스냅샷의 DB 우선/파일 폴백 저장소."""

from __future__ import annotations

import json
import os
from pathlib import Path
import tempfile
from typing import Any

from . import db
from .config import get_settings


def snapshot_path(topic: str, snapshot_date_et: str) -> Path:
    return (
        Path(get_settings().data_root)
        / "snapshots"
        / "prediction-markets"
        / topic
        / f"{snapshot_date_et}.json"
    )


def snapshot_exists(topic: str, snapshot_date_et: str) -> bool:
    db_exists = db.prediction_market_snapshot_exists(topic, snapshot_date_et)
    return bool(db_exists) or snapshot_path(topic, snapshot_date_et).is_file()


def load_latest_snapshot(topic: str, through_date_et: str) -> dict[str, Any] | None:
    """Load the newest immutable observation no later than ``through_date_et``."""
    from_db = db.load_prediction_market_snapshot(topic, through_date_et)
    if from_db is not None:
        return from_db
    directory = snapshot_path(topic, through_date_et).parent
    if not directory.is_dir():
        return None
    for candidate in sorted(directory.glob("*.json"), reverse=True):
        if candidate.stem > through_date_et:
            continue
        try:
            payload = json.loads(candidate.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError, TypeError):
            continue
        if isinstance(payload, dict):
            return payload
    return None


def _fsync_directory(directory: Path) -> None:
    descriptor = os.open(directory, os.O_RDONLY)
    try:
        os.fsync(descriptor)
    finally:
        os.close(descriptor)


def store_snapshot_file(envelope: dict[str, Any]) -> str:
    topic = str(envelope.get("topic") or "")
    snapshot_date_et = str(envelope.get("snapshot_date_et") or "")
    if not topic or not snapshot_date_et:
        raise ValueError("prediction snapshot requires topic and snapshot_date_et")
    final = snapshot_path(topic, snapshot_date_et)
    final.parent.mkdir(parents=True, exist_ok=True)
    fd, temp_name = tempfile.mkstemp(prefix=f".{snapshot_date_et}.", suffix=".tmp", dir=final.parent)
    temp = Path(temp_name)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(envelope, handle, ensure_ascii=False, sort_keys=True, default=str)
            handle.flush()
            os.fsync(handle.fileno())
        try:
            os.link(temp, final)
        except FileExistsError:
            return "exists"
        _fsync_directory(final.parent)
        return "inserted"
    finally:
        try:
            temp.unlink()
        except FileNotFoundError:
            pass


def store_snapshot(envelope: dict[str, Any]) -> str:
    result = db.insert_prediction_market_snapshot(envelope)
    if result in {"inserted", "exists"}:
        return result
    return store_snapshot_file(envelope)
