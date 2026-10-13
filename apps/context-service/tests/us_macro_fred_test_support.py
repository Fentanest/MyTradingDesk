"""FRED 페처 테스트 지원 — 네트워크 대신 관측치 스텁을 주입한다."""

from __future__ import annotations

from service.providers.adapters import us_macro_fred


def use_api_key(monkeypatch, key: str = "x" * 32) -> None:
    monkeypatch.setenv(us_macro_fred.FRED_API_KEY_ENV, key)


def clear_api_key(monkeypatch) -> None:
    monkeypatch.delenv(us_macro_fred.FRED_API_KEY_ENV, raising=False)


def patch_observations(monkeypatch, observations: list[dict], *, calls: list[dict] | None = None) -> None:
    """``request_observations`` 를 결정적 스텁으로 교체한다."""

    def _stub(series_id, *, observation_start, observation_end, api_key, timeout_seconds):
        if calls is not None:
            calls.append(
                {
                    "series_id": series_id,
                    "observation_start": observation_start,
                    "observation_end": observation_end,
                    "api_key": api_key,
                    "timeout_seconds": timeout_seconds,
                }
            )
        return list(observations)

    monkeypatch.setattr(us_macro_fred, "request_observations", _stub)


def patch_observations_raising(monkeypatch, exc: Exception) -> None:
    def _stub(series_id, **kwargs):
        del series_id, kwargs
        raise exc

    monkeypatch.setattr(us_macro_fred, "request_observations", _stub)


def observation(day: str, value: str) -> dict:
    return {"date": day, "value": value, "realtime_start": day, "realtime_end": day}
