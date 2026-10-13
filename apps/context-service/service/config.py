"""context-service 런타임 설정과 영속 데이터 루트 선택.

Track D 결론: Compose의 앱 루트 ``/app/data`` 또는 저장소 최상위
``data/context-service``만 사용한다. 종전 ``/app/data/context-service``와
cwd/소스트리 fallback은 새 앱 루트 계약을 깨거나 실행 잔재를 만들기 때문에 기각한다.
"""

from __future__ import annotations

import os
from dataclasses import dataclass
from functools import lru_cache
from pathlib import Path
from .scope_profiles import (
    KrContextScopeProfile,
    UsContextScopeProfile,
    get_kr_context_scope_profile,
    get_us_context_scope_profile,
)


def _default_data_root() -> str:
    return os.getenv("CONTEXT_SERVICE_DATA_ROOT", "").strip()


def _repository_data_root() -> str:
    """Return the repo-level runtime root when executing from a source checkout."""
    for parent in Path(__file__).resolve().parents:
        if (parent / "docker-compose.yml").is_file():
            return str(parent / "data" / "context-service")
    return ""


@dataclass(frozen=True)
class Settings:
    host: str = os.getenv("CONTEXT_SERVICE_HOST", "0.0.0.0")
    port: int = int(os.getenv("PORT", os.getenv("CONTEXT_SERVICE_PORT", "8003")))
    data_root: str = _default_data_root()
    bundle_ttl_seconds: int = int(os.getenv("CONTEXT_SERVICE_BUNDLE_TTL_SECONDS", "900"))
    # fresh build를 몇 번 재시도한 뒤에야 캐시(stale)로 폴백할지. 의도: 항상 새 정보를
    # 긁어다 주되, 데이터 소스 문제로 반복 시도해도 못 얻을 때만 캐시를 준다.
    bundle_build_max_attempts: int = max(
        1, int(os.getenv("CONTEXT_SERVICE_BUNDLE_BUILD_MAX_ATTEMPTS", "3"))
    )
    bundle_build_retry_backoff_seconds: float = max(
        0.0, float(os.getenv("CONTEXT_SERVICE_BUNDLE_BUILD_RETRY_BACKOFF_SECONDS", "1.5"))
    )
    # 클라이언트 180초보다 먼저 서버가 fresh-build 시도를 끝내고 stale/오류를
    # 결정하도록 한다. 재시도와 backoff를 모두 합친 단일 wall-clock 예산이다.
    bundle_build_deadline_seconds: float = max(
        0.1, float(os.getenv("CONTEXT_SERVICE_BUNDLE_BUILD_DEADLINE_SECONDS", "150"))
    )
    # Prefer OPEN_TRADING_API_BASE_URL; fall back to DOCKER_BASE_URL for
    # backward-compat when context-service runs in Docker alongside api-gateway.
    # TradingAgents uses OPEN_TRADING_API_BASE_URL only (no DOCKER fallback)
    # because docker-compose.yml injects it directly.
    open_trading_api_base_url: str = os.getenv(
        "OPEN_TRADING_API_BASE_URL",
        os.getenv("OPEN_TRADING_API_DOCKER_BASE_URL", "http://api-gateway:2997"),
    )
    # Optional Postgres for structured bundle persistence. When unset, the service
    # falls back to file storage (so it keeps working without a DB).
    database_url: str = os.getenv("CONTEXT_SERVICE_DATABASE_URL", os.getenv("DATABASE_URL", ""))
    # Background refresher: proactively rebuilds recently-requested bundles before their
    # TTL expires, so the DB always holds the latest revision (new data shows up without
    # waiting for the next user request). Disable with CONTEXT_SERVICE_AUTO_REFRESH=false.
    auto_refresh_enabled: bool = os.getenv(
        "CONTEXT_SERVICE_AUTO_REFRESH", "true"
    ).strip().lower() in {"1", "true", "yes", "on"}
    refresh_interval_seconds: int = int(
        os.getenv("CONTEXT_SERVICE_REFRESH_INTERVAL_SECONDS", "120")
    )
    # Only keep refreshing bundles requested within this window (so the scheduler does not
    # rebuild forever for tickers nobody looks at).
    refresh_active_window_seconds: int = int(
        os.getenv("CONTEXT_SERVICE_REFRESH_ACTIVE_WINDOW_SECONDS", "3600")
    )


# ⚠ `Settings` 의 모든 필드 기본값은 **클래스 본문의 `os.getenv(...)`** 다. 즉 값이
# **모듈 임포트 시점에 굳는다.** 아래 `lru_cache` 를 `cache_clear()` 해도 `Settings()`
# 는 이미 굳은 클래스 기본값을 다시 쓸 뿐이라, **임포트 뒤에 바꾼 env 는 반영되지
# 않는다.** 런타임에 env 를 바꿔 설정을 갈아 끼우려면 이 클래스부터 고쳐야 한다.
#
# 실측으로 밟았다(2026-08-19): `test_db_persistence` 가 `monkeypatch.setenv` +
# `cache_clear()` 로 DB 를 끄려 했는데, 다른 테스트 파일이 먼저 `service.config` 를
# 임포트해 둔 경우에만 실패했다. 단독 실행에서는 임포트가 그 테스트 안에서 일어나
# 우연히 통과했다. 해결은 `tests/conftest.py` 가 **임포트 전에** env 를 정리하는 것이다.
@lru_cache(maxsize=1)
def get_settings() -> Settings:
    settings = Settings()
    candidates = [
        settings.data_root,
        _repository_data_root(),
        "/app/data",
    ]
    for candidate in candidates:
        if not candidate:
            continue
        try:
            Path(candidate).mkdir(parents=True, exist_ok=True)
            return Settings(
                host=settings.host,
                port=settings.port,
                data_root=str(Path(candidate)),
                bundle_ttl_seconds=settings.bundle_ttl_seconds,
                bundle_build_max_attempts=settings.bundle_build_max_attempts,
                bundle_build_retry_backoff_seconds=settings.bundle_build_retry_backoff_seconds,
                bundle_build_deadline_seconds=settings.bundle_build_deadline_seconds,
                open_trading_api_base_url=settings.open_trading_api_base_url,
                database_url=settings.database_url,
                auto_refresh_enabled=settings.auto_refresh_enabled,
                refresh_interval_seconds=settings.refresh_interval_seconds,
                refresh_active_window_seconds=settings.refresh_active_window_seconds,
            )
        except PermissionError:
            continue
    raise PermissionError("No writable context-service data_root candidate was available")
