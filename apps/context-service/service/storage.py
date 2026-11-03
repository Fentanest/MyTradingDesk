from __future__ import annotations

import json
import logging
import re
import time
from pathlib import Path
from typing import Any

from . import db
from .config import get_settings

logger = logging.getLogger(__name__)


def _safe_component(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9._-]+", "_", (value or "").strip())
    return cleaned or "unknown"


def _root() -> Path:
    return Path(get_settings().data_root)


def _bundle_dir(market: str, ticker: str, analysis_date: str) -> Path:
    return _root() / "bundles" / _safe_component(market) / _safe_component(ticker) / _safe_component(analysis_date)


def _latest_dir(kind: str, market: str, ticker: str) -> Path:
    return _root() / kind / _safe_component(market) / _safe_component(ticker)


def _scope_suffix(scope: str) -> str:
    normalized = _safe_component(scope or "bundle")
    return "" if normalized == "bundle" else f"_{normalized}"


def _bundle_path(market: str, ticker: str, analysis_date: str, scope: str = "bundle") -> Path:
    return _bundle_dir(market, ticker, analysis_date) / f"bundle{_scope_suffix(scope)}.json"


def _bundle_history_path() -> Path:
    return _root() / "diagnostics" / "bundle-build-history.jsonl"


def store_bundle(bundle: dict[str, Any]) -> bool | None:
    market = str(bundle.get("market") or "unknown")
    ticker = str(bundle.get("ticker") or "unknown")
    analysis_date = str(bundle.get("analysis_date") or "latest")
    scope = str(bundle.get("scope") or "bundle")
    stored_at = time.strftime("%Y%m%dT%H%M%SZ", time.gmtime())

    # Structured durable mirror + revision history. When the DB says this is
    # unchanged, keep the existing file/latest payload stable too so UI
    # background refresh does not repaint just because generated_at changed.
    db_result = db.store_bundle(bundle)
    if db_result is False:
        return db_result

    bundle_dir = _bundle_dir(market, ticker, analysis_date)
    bundle_dir.mkdir(parents=True, exist_ok=True)
    latest_bundle_dir = _latest_dir("bundles", market, ticker)
    latest_bundle_dir.mkdir(parents=True, exist_ok=True)
    raw_dir = _latest_dir("raw", market, ticker)
    raw_dir.mkdir(parents=True, exist_ok=True)
    normalized_dir = _latest_dir("normalized", market, ticker)
    normalized_dir.mkdir(parents=True, exist_ok=True)

    raw_payload = {
        "generated_at": bundle.get("generated_at"),
        "ticker": ticker,
        "market": market,
        "analysis_date": analysis_date,
        "scope": scope,
        "analyst_blocks": bundle.get("analyst_blocks", {}),
        "source_status": bundle.get("source_status", {}),
        "warnings": bundle.get("warnings", []),
    }
    normalized_payload = {
        "generated_at": bundle.get("generated_at"),
        "ticker": ticker,
        "market": market,
        "analysis_date": analysis_date,
        "scope": scope,
        "panels": bundle.get("panels", {}),
        "overview": bundle.get("overview", {}),
    }

    bundle_path = _bundle_path(market, ticker, analysis_date, scope)
    latest_path = latest_bundle_dir / f"latest{_scope_suffix(scope)}.json"
    raw_latest_path = raw_dir / f"latest{_scope_suffix(scope)}.json"
    normalized_latest_path = normalized_dir / f"latest{_scope_suffix(scope)}.json"

    _write_json(bundle_path, bundle)
    _write_json(latest_path, bundle)
    _write_json(raw_dir / f"raw{_scope_suffix(scope)}_{stored_at}.json", raw_payload)
    _write_json(raw_latest_path, raw_payload)
    _write_json(normalized_latest_path, normalized_payload)

    if scope == "bundle":
        _write_json(latest_bundle_dir / "latest.json", bundle)
        _write_json(raw_dir / "latest.json", raw_payload)
        _write_json(normalized_dir / "latest.json", normalized_payload)

    return db_result


def append_bundle_build_history(entry: dict[str, Any]) -> None:
    path = _bundle_history_path()
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("a", encoding="utf-8") as handle:
        handle.write(json.dumps(entry, ensure_ascii=False))
        handle.write("\n")


def load_recent_bundle_build_history(limit: int = 12) -> list[dict[str, Any]]:
    path = _bundle_history_path()
    if limit <= 0 or not path.exists():
        return []
    try:
        lines = path.read_text(encoding="utf-8").splitlines()
    except Exception as exc:
        logger.warning("failed reading bundle build history %s: %s", path, exc)
        return []

    events: list[dict[str, Any]] = []
    for raw in reversed(lines):
        if len(events) >= limit:
            break
        line = raw.strip()
        if not line:
            continue
        try:
            payload = json.loads(line)
        except Exception as exc:
            logger.debug("skipping malformed bundle history line in %s: %s", path, exc)
            continue
        if isinstance(payload, dict):
            events.append(payload)
    return events


def _load_json_if_fresh(path: Path, ttl_seconds: int) -> dict[str, Any] | None:
    if not path.exists():
        return None
    try:
        if time.time() - path.stat().st_mtime > ttl_seconds:
            return None
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:
        logger.debug("cached json read failed for %s (treated as miss): %s", path, exc)
        return None


def load_cached_bundle(
    market: str,
    ticker: str,
    ttl_seconds: int,
    analysis_date: str,
    scope: str = "bundle",
) -> dict[str, Any] | None:
    from_db = db.load_bundle(market, ticker, analysis_date, scope, ttl_seconds=ttl_seconds)
    if from_db is not None:
        return from_db
    return _load_json_if_fresh(_bundle_path(market, ticker, analysis_date, scope), ttl_seconds)


def load_latest_bundle(market: str, ticker: str, ttl_seconds: int, scope: str = "bundle") -> dict[str, Any] | None:
    # Prefer the durable DB copy (survives container/volume churn); fall back to file.
    from_db = db.load_latest_bundle(market, ticker, scope, ttl_seconds=ttl_seconds)
    if from_db is not None:
        return from_db
    latest_path = _latest_dir("bundles", market, ticker) / f"latest{_scope_suffix(scope)}.json"
    return _load_json_if_fresh(latest_path, ttl_seconds)


def _write_json(path: Path, payload: dict[str, Any]) -> None:
    path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
