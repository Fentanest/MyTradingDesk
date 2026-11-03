"""Structured Postgres persistence for context bundles.

Best-effort by design: when no DATABASE_URL is configured, or the database is
unreachable, every function quietly no-ops (store) or returns None (load) so the
service keeps working off file storage. The DB is the structured source of truth
for what the providers scraped, plus a revision history for change detection.

P4c 결론: ``market_candles`` 132,864행은 E4-DISP ①~⑤로 전수 처분되어
DDL·route·client를 제거했다. 다른 구조화 테이블은 이 이관의 범위가 아니므로
유지한다.
"""
from __future__ import annotations

import hashlib
import json
import logging
import threading
from datetime import UTC, date, datetime, time, timedelta
from typing import Any

from .config import get_settings

logger = logging.getLogger("context-service.db")
_lock = threading.RLock()
_conn: Any = None
_init_done = False
_disabled = False  # set True after a hard failure (e.g. driver missing) to stop retrying

_SCHEMA = """
CREATE TABLE IF NOT EXISTS context_bundles (
    market         text NOT NULL,
    ticker         text NOT NULL,
    analysis_date  text NOT NULL,
    scope          text NOT NULL DEFAULT 'bundle',
    content_hash   text,
    generated_at   text,
    stored_at      timestamptz NOT NULL DEFAULT now(),
    payload        jsonb NOT NULL,
    PRIMARY KEY (market, ticker, analysis_date, scope)
);
CREATE INDEX IF NOT EXISTS idx_context_bundles_latest
    ON context_bundles (market, ticker, scope, stored_at DESC);

CREATE TABLE IF NOT EXISTS context_bundle_revisions (
    id            bigserial PRIMARY KEY,
    market        text NOT NULL,
    ticker        text NOT NULL,
    analysis_date text NOT NULL,
    scope         text NOT NULL,
    content_hash  text,
    generated_at  text,
    stored_at     timestamptz NOT NULL DEFAULT now(),
    payload       jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_context_revisions_key
    ON context_bundle_revisions (market, ticker, scope, stored_at DESC);

CREATE TABLE IF NOT EXISTS instrument_profiles (
    market       text NOT NULL,
    symbol       text NOT NULL,
    name         text,
    exchange     text,
    sector       text,
    industry     text,
    source       text NOT NULL DEFAULT 'context-service',
    as_of_date   date,
    metadata     jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (market, symbol)
);
CREATE INDEX IF NOT EXISTS idx_instrument_profiles_updated
    ON instrument_profiles (updated_at DESC);

CREATE TABLE IF NOT EXISTS position_break_evens (
    account_scope      text NOT NULL DEFAULT 'default',
    market             text NOT NULL,
    symbol             text NOT NULL,
    quantity           numeric,
    average_price      numeric,
    break_even_price   numeric,
    fees               numeric,
    taxes              numeric,
    currency           text,
    source             text NOT NULL DEFAULT 'context-service',
    as_of              timestamptz,
    metadata           jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_scope, market, symbol)
);
CREATE INDEX IF NOT EXISTS idx_position_break_evens_updated
    ON position_break_evens (updated_at DESC);

CREATE TABLE IF NOT EXISTS prediction_market_snapshot (
    topic             text NOT NULL,
    snapshot_date_et  date NOT NULL,
    status            text NOT NULL,
    price_source      text,
    fetched_at        timestamptz,
    stored_at         timestamptz NOT NULL DEFAULT now(),
    payload           jsonb NOT NULL,
    PRIMARY KEY (topic, snapshot_date_et)
);
"""


def is_enabled() -> bool:
    return bool(get_settings().database_url) and not _disabled


def content_hash(bundle: dict[str, Any]) -> str:
    """Stable hash of the meaningful scraped content (ignores volatile timestamps),
    so we can tell whether a freshly built bundle actually changed."""
    material = {
        "analyst_blocks": bundle.get("analyst_blocks", {}),
        "panels": bundle.get("panels", {}),
        "overview": bundle.get("overview", {}),
    }
    raw = json.dumps(material, ensure_ascii=False, sort_keys=True, default=str)
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


def _json_payload(value: Any) -> str:
    return json.dumps(value or {}, ensure_ascii=False, default=str)


def _normalize_key(value: str, *, upper: bool = False) -> str:
    normalized = (value or "").strip()
    if not normalized:
        return "unknown"
    return normalized.upper() if upper else normalized.lower()


def _parse_date(value: Any) -> date | None:
    if value in (None, ""):
        return None
    if isinstance(value, date) and not isinstance(value, datetime):
        return value
    text = str(value).strip()
    if not text:
        return None
    for fmt in ("%Y-%m-%d", "%Y%m%d"):
        try:
            return datetime.strptime(text, fmt).date()
        except ValueError:
            continue
    return None


def _parse_ts(value: Any, *, end_boundary: bool = False) -> datetime:
    if isinstance(value, datetime):
        dt = value
    elif isinstance(value, (int, float)):
        dt = datetime.fromtimestamp(float(value), UTC)
    else:
        text = str(value or "").strip()
        if not text:
            raise ValueError("timestamp is required")
        parsed_date = _parse_date(text)
        if parsed_date is not None:
            if end_boundary:
                parsed_date = parsed_date + timedelta(days=1)
            return datetime.combine(parsed_date, time.min, tzinfo=UTC)
        if text.endswith("Z"):
            text = f"{text[:-1]}+00:00"
        dt = datetime.fromisoformat(text)
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=UTC)
    return dt.astimezone(UTC)


def _as_float(value: Any) -> float:
    try:
        return float(value)
    except Exception:
        return 0.0


def _profile_from_bundle(bundle: dict[str, Any]) -> dict[str, Any] | None:
    panels = bundle.get("panels")
    if not isinstance(panels, dict):
        return None
    overview_panel = panels.get("company_overview")
    if not isinstance(overview_panel, dict):
        return None
    meta = overview_panel.get("meta")
    if not isinstance(meta, dict):
        return None
    profile = meta.get("company_profile")
    if not isinstance(profile, dict) or not profile:
        return None
    symbol = str(profile.get("ticker") or bundle.get("ticker") or "").strip().upper()
    if not symbol:
        return None
    market = str(bundle.get("market") or "unknown").strip().lower()
    metadata = {
        "profile": profile,
        "overview": bundle.get("overview") or {},
        "panel_meta": meta,
        "requested_ticker": bundle.get("requested_ticker"),
        "normalized_ticker": bundle.get("normalized_ticker"),
    }
    return {
        "market": market,
        "symbol": symbol,
        "name": profile.get("name") or profile.get("stock_name"),
        "exchange": profile.get("exchange") or profile.get("market"),
        "sector": profile.get("sector"),
        "industry": profile.get("industry") or profile.get("industry_code"),
        "source": "context_bundle",
        "as_of_date": _parse_date(bundle.get("analysis_date")),
        "metadata": metadata,
    }


def _mirror_profile_from_bundle(bundle: dict[str, Any]) -> None:
    profile = _profile_from_bundle(bundle)
    if profile is not None:
        upsert_instrument_profile(profile)


def _get_conn() -> Any:
    global _conn, _init_done, _disabled
    if not get_settings().database_url or _disabled:
        return None
    if _conn is not None:
        return _conn
    try:
        import psycopg  # psycopg3
    except Exception as exc:  # driver not installed
        logger.warning("psycopg not available, DB persistence disabled: %s", exc)
        _disabled = True
        return None
    try:
        conn = psycopg.connect(get_settings().database_url, autocommit=True, connect_timeout=5)
        if not _init_done:
            with conn.cursor() as cur:
                cur.execute(_SCHEMA)
            _init_done = True
        _conn = conn
        return _conn
    except Exception as exc:
        logger.warning("context-service DB connect failed (will retry later): %s", exc)
        _conn = None
        return None


def _reset_conn() -> None:
    global _conn
    try:
        if _conn is not None:
            _conn.close()
    except Exception as exc:
        logger.debug("context-service DB close during reset failed (ignored): %s", exc)
    _conn = None


def insert_prediction_market_snapshot(envelope: dict[str, Any]) -> str:
    """불변 스냅샷 insert 결과: inserted | exists | unavailable."""
    if not is_enabled():
        return "unavailable"
    topic = str(envelope.get("topic") or "")
    snapshot_date_et = _parse_date(envelope.get("snapshot_date_et"))
    if not topic or snapshot_date_et is None:
        raise ValueError("prediction snapshot requires topic and snapshot_date_et")
    payload = json.dumps(envelope, ensure_ascii=False, default=str)
    with _lock:
        conn = _get_conn()
        if conn is None:
            return "unavailable"
        try:
            with conn.cursor() as cur:
                cur.execute(
                    """
                    INSERT INTO prediction_market_snapshot
                        (topic, snapshot_date_et, status, price_source, fetched_at, stored_at, payload)
                    VALUES (%s, %s, %s, %s, %s, now(), %s::jsonb)
                    ON CONFLICT (topic, snapshot_date_et) DO NOTHING
                    RETURNING topic
                    """,
                    (
                        topic,
                        snapshot_date_et,
                        str(envelope.get("status") or "unavailable"),
                        envelope.get("price_source"),
                        envelope.get("fetched_at"),
                        payload,
                    ),
                )
                return "inserted" if cur.fetchone() else "exists"
        except Exception as exc:
            logger.warning("prediction snapshot DB insert failed: %s", exc)
            _reset_conn()
            return "unavailable"


def prediction_market_snapshot_exists(topic: str, snapshot_date_et: str) -> bool | None:
    if not is_enabled():
        return None
    with _lock:
        conn = _get_conn()
        if conn is None:
            return None


def load_prediction_market_snapshot(
    topic: str, through_date_et: str
) -> dict[str, Any] | None:
    """Return the latest immutable topic snapshot on or before the ET date."""
    if not is_enabled():
        return None
    through_date = _parse_date(through_date_et)
    if through_date is None:
        return None
    with _lock:
        conn = _get_conn()
        if conn is None:
            return None
        try:
            with conn.cursor() as cur:
                cur.execute(
                    """
                    SELECT payload
                    FROM prediction_market_snapshot
                    WHERE topic=%s AND snapshot_date_et<=%s
                    ORDER BY snapshot_date_et DESC
                    LIMIT 1
                    """,
                    (topic, through_date),
                )
                row = cur.fetchone()
                return dict(row[0]) if row and isinstance(row[0], dict) else None
        except Exception as exc:
            logger.warning("prediction snapshot DB load failed: %s", exc)
            _reset_conn()
            return None
        try:
            with conn.cursor() as cur:
                cur.execute(
                    "SELECT 1 FROM prediction_market_snapshot WHERE topic=%s AND snapshot_date_et=%s",
                    (topic, _parse_date(snapshot_date_et)),
                )
                return cur.fetchone() is not None
        except Exception as exc:
            logger.warning("prediction snapshot DB existence check failed: %s", exc)
            _reset_conn()
            return None


def store_bundle(bundle: dict[str, Any]) -> bool | None:
    """Upsert the latest bundle and append a revision when content changed.

    Returns True for a new/changed payload, False for an unchanged payload, and
    None when DB persistence is disabled or failed. UI callers use this to avoid
    repainting unchanged background refreshes; TradingAgents can still consume
    the freshly scraped in-memory bundle.
    """
    if not is_enabled():
        return None
    market = str(bundle.get("market") or "unknown")
    ticker = str(bundle.get("ticker") or "unknown")
    analysis_date = str(bundle.get("analysis_date") or "latest")
    scope = str(bundle.get("scope") or "bundle")
    digest = content_hash(bundle)
    generated_at = bundle.get("generated_at")
    payload = json.dumps(bundle, ensure_ascii=False, default=str)
    with _lock:
        conn = _get_conn()
        if conn is None:
            return None
        try:
            with conn.cursor() as cur:
                cur.execute(
                    "SELECT content_hash FROM context_bundles "
                    "WHERE market=%s AND ticker=%s AND analysis_date=%s AND scope=%s",
                    (market, ticker, analysis_date, scope),
                )
                row = cur.fetchone()
                changed = row is None or row[0] != digest
                if changed:
                    cur.execute(
                        """
                        INSERT INTO context_bundles
                            (market, ticker, analysis_date, scope, content_hash, generated_at, stored_at, payload)
                        VALUES (%s, %s, %s, %s, %s, %s, now(), %s::jsonb)
                        ON CONFLICT (market, ticker, analysis_date, scope) DO UPDATE SET
                            content_hash = EXCLUDED.content_hash,
                            generated_at = EXCLUDED.generated_at,
                            stored_at    = now(),
                            payload      = EXCLUDED.payload
                        """,
                        (market, ticker, analysis_date, scope, digest, generated_at, payload),
                    )
                    cur.execute(
                        """
                        INSERT INTO context_bundle_revisions
                            (market, ticker, analysis_date, scope, content_hash, generated_at, payload)
                        VALUES (%s, %s, %s, %s, %s, %s, %s::jsonb)
                        """,
                        (market, ticker, analysis_date, scope, digest, generated_at, payload),
                    )
                else:
                    cur.execute(
                        """
                        UPDATE context_bundles
                        SET stored_at = now()
                        WHERE market=%s AND ticker=%s AND analysis_date=%s AND scope=%s
                        """,
                        (market, ticker, analysis_date, scope),
                    )
            _mirror_profile_from_bundle(bundle)
            return changed
        except Exception as exc:
            logger.warning("context-service DB store failed: %s", exc)
            _reset_conn()
            return None


def load_bundle(market: str, ticker: str, analysis_date: str, scope: str = "bundle", *, ttl_seconds: int | None = None) -> dict[str, Any] | None:
    if not is_enabled():
        return None
    with _lock:
        conn = _get_conn()
        if conn is None:
            return None
        try:
            with conn.cursor() as cur:
                cur.execute(
                    "SELECT payload FROM context_bundles "
                    "WHERE market=%s AND ticker=%s AND analysis_date=%s AND scope=%s"
                    + (" AND stored_at >= now() - (%s * interval '1 second')" if ttl_seconds is not None else ""),
                    (market, ticker, analysis_date, scope) + ((ttl_seconds,) if ttl_seconds is not None else ()),
                )
                row = cur.fetchone()
                payload = row[0] if row else None
            if payload is not None:
                _mirror_profile_from_bundle(payload)
            return payload
        except Exception as exc:
            logger.warning("context-service DB load failed: %s", exc)
            _reset_conn()
            return None


def load_latest_bundle(market: str, ticker: str, scope: str = "bundle", *, ttl_seconds: int | None = None) -> dict[str, Any] | None:
    if not is_enabled():
        return None
    with _lock:
        conn = _get_conn()
        if conn is None:
            return None
        try:
            with conn.cursor() as cur:
                cur.execute(
                    "SELECT payload FROM context_bundles "
                    "WHERE market=%s AND ticker=%s AND scope=%s "
                    + ("AND stored_at >= now() - (%s * interval '1 second') " if ttl_seconds is not None else "")
                    + "ORDER BY stored_at DESC LIMIT 1",
                    (market, ticker, scope) + ((ttl_seconds,) if ttl_seconds is not None else ()),
                )
                row = cur.fetchone()
                payload = row[0] if row else None
            if payload is not None:
                _mirror_profile_from_bundle(payload)
            return payload
        except Exception as exc:
            logger.warning("context-service DB load_latest failed: %s", exc)
            _reset_conn()
            return None


def revision_count(market: str, ticker: str, scope: str = "bundle") -> int:
    if not is_enabled():
        return 0
    with _lock:
        conn = _get_conn()
        if conn is None:
            return 0
        try:
            with conn.cursor() as cur:
                cur.execute(
                    "SELECT count(*) FROM context_bundle_revisions "
                    "WHERE market=%s AND ticker=%s AND scope=%s",
                    (market, ticker, scope),
                )
                row = cur.fetchone()
                return int(row[0]) if row else 0
        except Exception as exc:
            logger.warning("context-service DB revision_count failed: %s", exc)
            _reset_conn()
            return 0


def upsert_instrument_profile(profile: dict[str, Any]) -> bool:
    if not is_enabled():
        return False
    market = _normalize_key(str(profile.get("market") or "unknown"))
    symbol = _normalize_key(str(profile.get("symbol") or profile.get("ticker") or ""), upper=True)
    if symbol == "UNKNOWN":
        return False
    with _lock:
        conn = _get_conn()
        if conn is None:
            return False
        try:
            with conn.cursor() as cur:
                cur.execute(
                    """
                    INSERT INTO instrument_profiles
                        (market, symbol, name, exchange, sector, industry, source, as_of_date, metadata)
                    VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s::jsonb)
                    ON CONFLICT (market, symbol) DO UPDATE SET
                        name       = EXCLUDED.name,
                        exchange   = EXCLUDED.exchange,
                        sector     = EXCLUDED.sector,
                        industry   = EXCLUDED.industry,
                        source     = EXCLUDED.source,
                        as_of_date = EXCLUDED.as_of_date,
                        metadata   = EXCLUDED.metadata,
                        updated_at = now()
                    WHERE instrument_profiles.name IS DISTINCT FROM EXCLUDED.name
                       OR instrument_profiles.exchange IS DISTINCT FROM EXCLUDED.exchange
                       OR instrument_profiles.sector IS DISTINCT FROM EXCLUDED.sector
                       OR instrument_profiles.industry IS DISTINCT FROM EXCLUDED.industry
                       OR instrument_profiles.source IS DISTINCT FROM EXCLUDED.source
                       OR instrument_profiles.as_of_date IS DISTINCT FROM EXCLUDED.as_of_date
                       OR instrument_profiles.metadata IS DISTINCT FROM EXCLUDED.metadata
                    """,
                    (
                        market,
                        symbol,
                        profile.get("name"),
                        profile.get("exchange"),
                        profile.get("sector"),
                        profile.get("industry"),
                        profile.get("source") or "context-service",
                        _parse_date(profile.get("as_of_date")),
                        _json_payload(profile.get("metadata") or profile),
                    ),
                )
            return True
        except Exception as exc:
            logger.warning("instrument profile DB upsert failed: %s", exc)
            _reset_conn()
            return False


def load_instrument_profile(market: str, symbol: str) -> dict[str, Any] | None:
    if not is_enabled():
        return None
    with _lock:
        conn = _get_conn()
        if conn is None:
            return None
        try:
            with conn.cursor() as cur:
                cur.execute(
                    """
                    SELECT market, symbol, name, exchange, sector, industry, source,
                           as_of_date, metadata, updated_at
                    FROM instrument_profiles
                    WHERE market=%s AND symbol=%s
                    """,
                    (_normalize_key(market), _normalize_key(symbol, upper=True)),
                )
                row = cur.fetchone()
                if not row:
                    return None
                return {
                    "market": row[0],
                    "symbol": row[1],
                    "name": row[2],
                    "exchange": row[3],
                    "sector": row[4],
                    "industry": row[5],
                    "source": row[6],
                    "as_of_date": row[7].isoformat() if row[7] else None,
                    "metadata": row[8] or {},
                    "updated_at": row[9].isoformat() if row[9] else None,
                }
        except Exception as exc:
            logger.warning("instrument profile DB load failed: %s", exc)
            _reset_conn()
            return None


def upsert_position_break_even(payload: dict[str, Any]) -> bool:
    if not is_enabled():
        return False
    market = _normalize_key(str(payload.get("market") or "unknown"))
    symbol = _normalize_key(str(payload.get("symbol") or ""), upper=True)
    if symbol == "UNKNOWN":
        return False
    with _lock:
        conn = _get_conn()
        if conn is None:
            return False
        try:
            with conn.cursor() as cur:
                cur.execute(
                    """
                    INSERT INTO position_break_evens
                        (account_scope, market, symbol, quantity, average_price, break_even_price,
                         fees, taxes, currency, source, as_of, metadata)
                    VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s::jsonb)
                    ON CONFLICT (account_scope, market, symbol) DO UPDATE SET
                        quantity         = EXCLUDED.quantity,
                        average_price    = EXCLUDED.average_price,
                        break_even_price = EXCLUDED.break_even_price,
                        fees             = EXCLUDED.fees,
                        taxes            = EXCLUDED.taxes,
                        currency         = EXCLUDED.currency,
                        source           = EXCLUDED.source,
                        as_of            = EXCLUDED.as_of,
                        metadata         = EXCLUDED.metadata,
                        updated_at       = now()
                    """,
                    (
                        str(payload.get("account_scope") or "default"),
                        market,
                        symbol,
                        payload.get("quantity"),
                        payload.get("average_price"),
                        payload.get("break_even_price"),
                        payload.get("fees"),
                        payload.get("taxes"),
                        payload.get("currency"),
                        payload.get("source") or "context-service",
                        _parse_ts(payload.get("as_of")) if payload.get("as_of") else None,
                        _json_payload(payload.get("metadata") or payload),
                    ),
                )
            return True
        except Exception as exc:
            logger.warning("position break-even DB upsert failed: %s", exc)
            _reset_conn()
            return False


def load_position_break_even(account_scope: str, market: str, symbol: str) -> dict[str, Any] | None:
    if not is_enabled():
        return None
    with _lock:
        conn = _get_conn()
        if conn is None:
            return None
        try:
            with conn.cursor() as cur:
                cur.execute(
                    """
                    SELECT account_scope, market, symbol, quantity, average_price,
                           break_even_price, fees, taxes, currency, source, as_of,
                           metadata, updated_at
                    FROM position_break_evens
                    WHERE account_scope=%s AND market=%s AND symbol=%s
                    """,
                    (
                        str(account_scope or "default"),
                        _normalize_key(market),
                        _normalize_key(symbol, upper=True),
                    ),
                )
                row = cur.fetchone()
                if not row:
                    return None
                return {
                    "account_scope": row[0],
                    "market": row[1],
                    "symbol": row[2],
                    "quantity": _as_float(row[3]),
                    "average_price": _as_float(row[4]),
                    "break_even_price": _as_float(row[5]),
                    "fees": _as_float(row[6]),
                    "taxes": _as_float(row[7]),
                    "currency": row[8],
                    "source": row[9],
                    "as_of": row[10].isoformat() if row[10] else None,
                    "metadata": row[11] or {},
                    "updated_at": row[12].isoformat() if row[12] else None,
                }
        except Exception as exc:
            logger.warning("position break-even DB load failed: %s", exc)
            _reset_conn()
            return None
