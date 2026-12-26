"""테스트 격리 — 호스트 환경과 바깥 망이 결과를 바꾸지 못하게 한다.

# 왜 있나

`context-full` 스위트가 **실행 환경에 따라 다른 답을 냈다.** 두 원인이 겹쳐 있었다.

## ① 호스트 `.env` 유출

`docker compose run` 은 서비스의 `env_file` 을 그대로 물려주므로, 운영값이 테스트
안으로 들어온다. 실측(2026-08-19): `.env` 의 `CONTEXT_SERVICE_KR_BUNDLE_TOSS_LIMIT=20`
이 그대로 새어 들어와 코드 프리셋 3 을 기대하는 테스트가 `assert 20 == 3` 으로 깨졌다.
운영값을 바꿀 때마다 테스트가 깨지는 것은 **테스트가 코드가 아니라 배포 설정을 재고
있다**는 뜻이다.

스코프 프로필과 소셜 수집 설정 등 테스트 결과를 바꾸는 환경 변수만 지운다.
`CONTEXT_SERVICE_DATA_ROOT` 같은 경로 설정은 보존한다.

## ② 바깥 망

프로바이더 여럿이 실제 HTTP 를 친다. 망이 느리면 예산/타임아웃 테스트가 흔들리고,
`yf_retry` 는 3회 재시도에 2·4·8초 백오프라 한 번 걸리면 14초가 새어 나간다. 실측
스위트가 388건에 5분 47초였다.

차단은 `OSError` 로 한다 — 테스트 프레임워크 오류가 아니라 **망이 없는 상태**처럼
보여야 프로바이더의 정상적인 예외 경로를 타고 폴백 문구가 나온다. `RuntimeError` 로
던지면 `requests.RequestException` 만 잡는 코드에서 테스트가 엉뚱하게 깨진다.

`CONTEXT_SERVICE_TESTS_ALLOW_NETWORK=1` 로 끌 수 있다 — 실소스 대조가 필요할 때만.
"""

from __future__ import annotations

import atexit
import importlib.util
import os
import shutil
import socket
import sys
import tempfile
import threading
import time
from pathlib import Path
from types import SimpleNamespace
from urllib.parse import urlsplit

import pytest

if importlib.util.find_spec("mtd_shared") is None:
    _py_shared = Path(__file__).resolve().parents[2] / "py-shared"
    if (_py_shared / "mtd_shared").is_dir():
        sys.path.insert(0, str(_py_shared))

_TESTS_DIR = Path(__file__).resolve().parent
if str(_TESTS_DIR) not in sys.path:
    sys.path.insert(0, str(_TESTS_DIR))

_PY_SHARED_TESTS_DIR = Path(__file__).resolve().parents[2] / "py-shared" / "tests"
if _PY_SHARED_TESTS_DIR.is_dir() and str(_PY_SHARED_TESTS_DIR) not in sys.path:
    sys.path.insert(0, str(_PY_SHARED_TESTS_DIR))

# 테스트 결과에 영향을 주는 호스트 설정. 임시 DATA_ROOT 등은 보존한다.
_ISOLATED_ENV_PREFIXES = (
    "CONTEXT_SERVICE_KR_BUNDLE_",
    "CONTEXT_SERVICE_KR_PANEL_",
    "CONTEXT_SERVICE_US_BUNDLE_",
    "CONTEXT_SERVICE_US_PANEL_",
    "CONTEXT_SERVICE_REDDIT_",
    "CONTEXT_SERVICE_STOCKTWITS_",
    "CONTEXT_SERVICE_SOCIAL_",
    "REDDIT_",
)

# DB 를 물면 테스트가 개발 DB 상태를 읽는다. tz-matrix 하네스가 `-e` 로 비우고 있지만
# 하네스 밖(`pytest` 직접 실행)에서도 같아야 하므로 여기서 다시 지운다.
_DB_ENV_KEYS = ("DATABASE_URL", "CONTEXT_SERVICE_DATABASE_URL")

# 망 차단 예외. 로컬 루프백은 테스트가 띄우는 임시 서버용으로 열어 둔다.
_LOCAL_HOSTS = frozenset({"127.0.0.1", "::1", "localhost", "0.0.0.0", ""})


def _scrub_host_env() -> list[str]:
    removed = []
    for key in list(os.environ):
        if key.startswith(_ISOLATED_ENV_PREFIXES) or key in _DB_ENV_KEYS:
            del os.environ[key]
            removed.append(key)
    return removed


# ── 모듈 수준에서 한 번 — 픽스처로는 늦다 ──────────────────────────────────
#
# `service/config.py` 의 `Settings` 는 **모든 필드 기본값이 클래스 본문의
# `os.getenv(...)`** 다. 즉 값이 **임포트 시점에 굳는다.** `get_settings` 의
# `lru_cache` 를 지워도 `Settings()` 는 이미 굳은 클래스 기본값을 다시 쓸 뿐이라,
# 임포트 뒤에 바꾼 env 는 반영되지 않는다.
#
# 픽스처는 테스트 함수 직전에 돈다 — 그때는 pytest 가 이미 테스트 모듈을 임포트했고
# 그 과정에서 `service.config` 도 임포트됐다. 그래서 픽스처만으로는 늦다.
# `conftest.py` 는 수집·임포트보다 먼저 실행되므로 여기가 유일하게 이른 자리다.
#
# 실측으로 밟았다(2026-08-19): 픽스처에서만 지웠더니
# `test_db_persistence::test_disabled_without_database_url` 이 **다른 파일과 함께
# 돌 때만** 깨졌다. 단독 실행에서는 `service.config` 임포트가 그 테스트 안에서
# 일어나 우연히 통과했다. 종전에 안 깨진 이유는 `tz-matrix-test.sh` 가 `-e` 로
# 빈 문자열을 넣어 굳는 값을 ""로 만들어 줬기 때문이고, 그 하네스 밖에서는
# 언제든 깨질 수 있는 상태였다.
_SCRUBBED_AT_IMPORT = _scrub_host_env()

# Compose test runs inherit the production `/app/data` volume.  SEC outbound
# audit, bundle history and raw caches must never be written there by
# mocks or network-blocked requests.  This must also happen before importing
# `service.config`, whose `Settings.data_root` default is frozen at import time.
_TEST_DATA_ROOT = tempfile.mkdtemp(prefix="mytradingdesk-context-tests-")
os.environ["CONTEXT_SERVICE_DATA_ROOT"] = _TEST_DATA_ROOT
atexit.register(shutil.rmtree, _TEST_DATA_ROOT, ignore_errors=True)

# 배경 스케줄러는 **임포트 시점 기본값**으로 켜짐이 결정된다
# (`Settings.auto_refresh_enabled`). 위와 같은 이유로
# 여기서 꺼야 한다. 테스트가 이 스케줄러를 검증하려면 자기 안에서 다시 켜면 된다.
os.environ["CONTEXT_SERVICE_AUTO_REFRESH"] = "false"
os.environ["PREDICTION_MARKET_SNAPSHOT_SCHEDULER_ENABLED"] = "false"
os.environ["FOMC_DISSENT_OBSERVATION_SCHEDULER_ENABLED"] = "false"
os.environ.setdefault("SEC_OPS_AUTH_REQUIRED", "false")


@pytest.fixture(autouse=True)
def isolate_host_env(monkeypatch: pytest.MonkeyPatch) -> None:
    """테스트 도중 새로 들어온 운영 설정을 지운다(파일 상단 ① 참고).

    임포트 시점 정리는 위에서 이미 했다. 이 픽스처가 여전히 필요한 이유는
    스코프 프로필 오버라이드(`_apply_profile_env_overrides`)가 **호출 때마다**
    `os.getenv` 를 읽기 때문이다 — 앞선 테스트가 흘린 값이 뒤 테스트를 바꾼다.
    """
    for key in list(os.environ):
        if key.startswith(_ISOLATED_ENV_PREFIXES) or key in _DB_ENV_KEYS:
            monkeypatch.delenv(key, raising=False)


def _host_of(address: object) -> str:
    if isinstance(address, tuple) and address:
        return str(address[0])
    return str(address)


@pytest.fixture(autouse=True)
def block_outbound_network(monkeypatch: pytest.MonkeyPatch, request) -> None:
    """바깥 망 연결을 끊는다(파일 상단 ② 참고).

    `socket.socket.connect` 한 곳만 막으면 `requests`·`urllib`·`httpx` 가 전부
    걸린다 — 셋 다 결국 이 메서드를 통과한다. DNS(`getaddrinfo`)는 막지 않는다:
    막아도 얻는 게 없고, 컨테이너 안에서는 실패가 더 느리다.
    """
    if os.getenv("CONTEXT_SERVICE_TESTS_ALLOW_NETWORK") == "1":
        return
    if request.node.get_closest_marker("allow_network") is not None:
        return

    real_connect = socket.socket.connect

    def guarded_connect(self: socket.socket, address: object):  # type: ignore[override]
        host = _host_of(address)
        if host in _LOCAL_HOSTS:
            return real_connect(self, address)  # type: ignore[arg-type]
        raise OSError(
            f"테스트에서 바깥 망 연결을 막았다: {host} "
            "(필요하면 @pytest.mark.allow_network 또는 "
            "CONTEXT_SERVICE_TESTS_ALLOW_NETWORK=1)"
        )

    monkeypatch.setattr(socket.socket, "connect", guarded_connect)

    # libcurl connects in C, outside the Python socket guard.
    from curl_cffi import requests as curl_requests

    real_curl_get = curl_requests.get

    def guarded_curl_get(url: str, *args, **kwargs):
        host = urlsplit(url).hostname
        if host not in _LOCAL_HOSTS:
            raise OSError(f"테스트에서 바깥 망 연결을 막았다: {host}")
        return real_curl_get(url, *args, **kwargs)

    monkeypatch.setattr(curl_requests, "get", guarded_curl_get)


# 서비스가 테스트 도중 띄우는 배경 워커의 스레드 이름.
#
# 이것들은 **데몬 스레드**라 테스트가 끝나도 계속 돈다. 그 상태로 다음 테스트가
# `monkeypatch.setattr(kr_provider, "get_...", fake)` 를 걸면, **남은 스레드가 그
# 가짜를 대신 호출한다.** 앞 테스트의 부작용이 뒤 테스트의 계측기에 기록된다.
#
# 실측으로 두 증상을 이걸로 설명했다(2026-08-19, 전체 스위트에서만 재현·단독 통과):
#   - `test_...macro_scope_keeps_full_policy_feed_kwargs` 가 `limit_per_source=1`
#     을 잡았다 — macro 스코프는 4 다. 1 은 **bundle** 값이고, 배경 워머가
#     `scope="bundle"` 로 돌리던 빌드의 kwargs 였다.
#   - `test_...shallower_market_snapshot_candidate_limit` 이 KIS 호출을 2회로
#     셌다. 한 번은 자기 것, 한 번은 남의 스레드 것이다.
#
# 이분 탐색으로는 안 잡힌다 — 특정 파일이 아니라 **앞선 어느 테스트든** 워커를
# 남기면 재현되고, 절반으로 자르면 타이밍이 달라져 사라진다. 패널 요청의 detached
# full-bundle warm은 2026-08-26에 소스 범위 격리 위반으로 프로덕션에서 제거했다.
# 아래 백스톱은 아직 존재하는 refresher/snapshot 워커만 감시한다.
_BACKGROUND_THREAD_PREFIXES = (
    "context-bundle-refresher",   # scheduler.py `BundleRefresher.start`
    "prediction-market-snapshot-",
)

# 남은 워커를 기다려 줄 상한(초).
#
# **기다리는 게 아니라 안 띄우는 게 본책이다.** 처음에는 이 join 만으로 막아 봤는데
# 스위트가 287초에서 900초 초과로 늘었다 — 테스트마다 실제로 워커가 남아 있었다는
# 뜻이다. full-bundle warm은 이제 제품 코드에서 존재하지 않고, 이 join은 나머지
# 스케줄러가 새어 나오는지를 잡는 **백스톱**으로만 짧게 둔다.
_BACKGROUND_JOIN_TIMEOUT = 2.0


@pytest.fixture(autouse=True)
def join_background_workers():
    """그래도 남은 배경 워커는 그 테스트 안에서 끝낸다(백스톱)."""
    yield
    deadline = time.monotonic() + _BACKGROUND_JOIN_TIMEOUT
    for thread in threading.enumerate():
        if thread is threading.main_thread() or not thread.is_alive():
            continue
        if not thread.name.startswith(_BACKGROUND_THREAD_PREFIXES):
            continue
        thread.join(timeout=max(0.0, deadline - time.monotonic()))


def pytest_configure(config: pytest.Config) -> None:
    config.addinivalue_line(
        "markers",
        "allow_network: 이 테스트만 바깥 망 연결을 허용한다(실소스 대조용).",
    )


@pytest.fixture(autouse=True)
def isolate_us_social_sources(isolate_host_env, monkeypatch, tmp_path):
    from service.providers.adapters import us_reddit, us_social_store

    monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_MIN_INTERVAL_SECONDS", "0")
    monkeypatch.setattr(us_social_store, "get_settings", lambda: SimpleNamespace(data_root=tmp_path))
    us_reddit._reset_request_state()
    yield
    us_reddit._reset_request_state()
