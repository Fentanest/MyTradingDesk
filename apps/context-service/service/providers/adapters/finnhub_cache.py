"""Finnhub raw 응답의 요청 정체성 캐시.

연속 데이터는 프로세스 전역 900초 single-flight로, 일·분기 주기 데이터는 원자 파일
캐시로 보존한다. 렌더 결과는 캐시하지 않으며 API token은 정체성·파일·로그 어디에도
넣지 않는다.
"""

from __future__ import annotations

from dataclasses import dataclass, replace
from datetime import UTC, datetime
import hashlib
import json
import os
from pathlib import Path
import re
import time
from typing import Any, Callable

from service.config import get_settings

from .source_cache import source_response_cache


SCHEMA_VERSION = 1
FAST_TTL_SECONDS = 15 * 60
ONE_DAY_SECONDS = 24 * 60 * 60
SEVEN_DAYS_SECONDS = 7 * ONE_DAY_SECONDS

_FAST_ENDPOINTS = frozenset({"/company-news", "/stock/metric"})
_ONE_DAY_ENDPOINTS = frozenset(
    {
        "/stock/insider-transactions",
        "/stock/insider-sentiment",
        "/stock/recommendation",
        "/stock/earnings",
        "/fda-advisory-committee-calendar",
    }
)
_SEVEN_DAY_ENDPOINTS = frozenset(
    {
        "/stock/lobbying",
        "/stock/usa-spending",
        "/stock/uspto-patent",
        "/stock/visa-application",
        "/stock/profile2",
    }
)


@dataclass(frozen=True)
class FinnhubRawResponse:
    payload: Any
    fetched_at: str
    endpoint: str
    normalized_params: dict[str, Any]
    stale: bool = False


def _utc_now() -> datetime:
    return datetime.now(UTC)


def _iso_utc(value: datetime) -> str:
    current = value.replace(tzinfo=UTC) if value.tzinfo is None else value.astimezone(UTC)
    return current.replace(microsecond=0).isoformat().replace("+00:00", "Z")


def _parse_iso_utc(value: Any) -> datetime | None:
    try:
        parsed = datetime.fromisoformat(str(value).replace("Z", "+00:00"))
    except (TypeError, ValueError):
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=UTC)
    return parsed.astimezone(UTC)


def _normalize_value(value: Any) -> Any:
    if isinstance(value, dict):
        return {str(key): _normalize_value(item) for key, item in sorted(value.items(), key=lambda pair: str(pair[0]))}
    if isinstance(value, (list, tuple)):
        return [_normalize_value(item) for item in value]
    if value is None or isinstance(value, (str, int, float, bool)):
        return value
    return str(value)


def normalize_params(params: dict[str, Any]) -> dict[str, Any]:
    return {
        str(key): _normalize_value(value)
        for key, value in sorted(params.items(), key=lambda pair: str(pair[0]))
        if str(key).lower() != "token"
    }


def request_identity(endpoint: str, params: dict[str, Any]) -> tuple[Any, ...]:
    normalized = normalize_params(params)
    canonical = json.dumps(normalized, ensure_ascii=True, sort_keys=True, separators=(",", ":"))
    return "finnhub", endpoint, canonical


def cache_policy(endpoint: str, params: dict[str, Any] | None = None) -> tuple[int, bool] | None:
    # 전역 뉴스는 현재 제품이 소비하는 general 카테고리만 종목 간 15분 캐시로 묶는다.
    # 다른 category까지 endpoint 문자열 하나로 같은 정책을 부여하지 않는다.
    if endpoint == "/news":
        category = str((params or {}).get("category") or "").strip().lower()
        return (FAST_TTL_SECONDS, False) if category == "general" else None
    if endpoint in _FAST_ENDPOINTS:
        return FAST_TTL_SECONDS, False
    if endpoint in _ONE_DAY_ENDPOINTS:
        return ONE_DAY_SECONDS, True
    if endpoint in _SEVEN_DAY_ENDPOINTS:
        return SEVEN_DAYS_SECONDS, True
    return None


def cache_path(endpoint: str, params: dict[str, Any]) -> Path:
    normalized = normalize_params(params)
    material = json.dumps(
        {"endpoint": endpoint, "normalized_params": normalized},
        ensure_ascii=True,
        sort_keys=True,
        separators=(",", ":"),
    )
    request_hash = hashlib.sha256(material.encode("utf-8")).hexdigest()
    endpoint_slug = re.sub(r"[^a-zA-Z0-9._-]+", "__", endpoint.strip("/")) or "root"
    return Path(get_settings().data_root) / "raw" / "finnhub" / endpoint_slug / f"{request_hash}.json"


def _fsync_directory(directory: Path) -> None:
    descriptor = os.open(directory, os.O_RDONLY)
    try:
        os.fsync(descriptor)
    finally:
        os.close(descriptor)


def _write_atomic(path: Path, response: FinnhubRawResponse) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(f".{path.name}.{os.getpid()}.{time.time_ns()}.tmp")
    envelope = {
        "schema_version": SCHEMA_VERSION,
        "endpoint": response.endpoint,
        "normalized_params": response.normalized_params,
        "fetched_at": response.fetched_at,
        "payload": response.payload,
    }
    try:
        with temporary.open("x", encoding="utf-8") as handle:
            json.dump(envelope, handle, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temporary, path)
        _fsync_directory(path.parent)
    finally:
        temporary.unlink(missing_ok=True)


def _load_file(path: Path, endpoint: str, params: dict[str, Any]) -> FinnhubRawResponse | None:
    try:
        envelope = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    normalized = normalize_params(params)
    if not isinstance(envelope, dict):
        return None
    if envelope.get("schema_version") != SCHEMA_VERSION:
        return None
    if envelope.get("endpoint") != endpoint or envelope.get("normalized_params") != normalized:
        return None
    if "payload" not in envelope or _parse_iso_utc(envelope.get("fetched_at")) is None:
        return None
    return FinnhubRawResponse(
        payload=envelope.get("payload"),
        fetched_at=str(envelope["fetched_at"]),
        endpoint=endpoint,
        normalized_params=normalized,
    )


def _is_fresh(response: FinnhubRawResponse, ttl_seconds: int, now: datetime) -> bool:
    fetched = _parse_iso_utc(response.fetched_at)
    return fetched is not None and max((now.astimezone(UTC) - fetched).total_seconds(), 0.0) <= ttl_seconds


def _memory_ttl_seconds(response: FinnhubRawResponse, ttl_seconds: int) -> float:
    # stale fallback은 장기 정상 엔트리가 아니다. 잠깐의 재시도 완충만 허용한다.
    if response.stale:
        return min(FAST_TTL_SECONDS, ttl_seconds)
    fetched = _parse_iso_utc(response.fetched_at)
    if fetched is None:
        return 0.0
    age_seconds = max((_utc_now() - fetched).total_seconds(), 0.0)
    # 파일 캐시에서 이미 소비한 수명을 메모리 적재 때 되돌리지 않는다.
    return max(float(ttl_seconds) - age_seconds, 0.0)


def _network_response(
    endpoint: str,
    params: dict[str, Any],
    network_loader: Callable[[], Any],
) -> FinnhubRawResponse:
    return FinnhubRawResponse(
        payload=network_loader(),
        fetched_at=_iso_utc(_utc_now()),
        endpoint=endpoint,
        normalized_params=normalize_params(params),
    )


def fetch_finnhub_raw(
    endpoint: str,
    params: dict[str, Any],
    network_loader: Callable[[], Any],
    *,
    force_refresh: bool = False,
) -> FinnhubRawResponse:
    policy = cache_policy(endpoint, params)
    if policy is None:
        return _network_response(endpoint, params, network_loader)
    ttl_seconds, file_backed = policy
    key = request_identity(endpoint, params)

    def load() -> FinnhubRawResponse:
        if not file_backed:
            return _network_response(endpoint, params, network_loader)
        path = cache_path(endpoint, params)
        cached = _load_file(path, endpoint, params)
        if cached is not None and not force_refresh and _is_fresh(cached, ttl_seconds, _utc_now()):
            return cached
        try:
            fresh = _network_response(endpoint, params, network_loader)
        except Exception:
            if cached is not None:
                return replace(cached, stale=True)
            raise
        _write_atomic(path, fresh)
        return fresh

    return source_response_cache.get_or_load(
        key,
        load,
        ttl_seconds=ttl_seconds,
        force_refresh=force_refresh,
        value_ttl_seconds=lambda response: _memory_ttl_seconds(
            response, ttl_seconds
        ),
    )
