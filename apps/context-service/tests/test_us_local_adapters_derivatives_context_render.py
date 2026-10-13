from __future__ import annotations

from datetime import datetime, timezone
from zoneinfo import ZoneInfo

from service.providers.adapters import us_microstructure


class FakeResponse:
    def __init__(self, payload):
        self._payload = payload

    def raise_for_status(self):
        return None

    def json(self):
        return self._payload


def test_qqq_spy_is_primary_and_kis_future_tr_is_never_called(monkeypatch):
    requested: list[tuple[str, dict[str, str]]] = []

    def fake_get(url, **kwargs):
        requested.append((url, kwargs.get("params") or {}))
        return FakeResponse(
            {
                "source": "ls-redis",
                "quotes": [
                    {"code": "QQQ", "present": True, "change_pct": "0.73", "price": 999.0},
                    {"code": "SPY", "present": True, "change_pct": -0.21, "price": 888.0},
                ],
            }
        )

    monkeypatch.setattr(us_microstructure, "_OPEN_TRADING_API_BASE_URL", "http://gateway/api")
    monkeypatch.setattr(us_microstructure.requests, "get", fake_get)
    monkeypatch.setattr(us_microstructure, "get_cftc_weekly_positioning", lambda product: None)
    monkeypatch.setattr(
        us_microstructure,
        "_now_us_equity",
        lambda: datetime(2026, 9, 1, 13, 0, tzinfo=ZoneInfo("America/New_York")),
    )

    rendered = us_microstructure.get_us_derivatives_context_summary("AAPL", "2026-09-01")

    assert "Primary price proxy: LS GSC/GSH Redis QQQ/SPY percentage snapshots" in rendered
    assert '"source": "In-house QQQ/SPY (Fallback)"' in rendered
    assert '"schema": "etf_percentage_fallback_v1"' in rendered
    assert '"percentage_basis": "16:00 ET Regular Market Close"' in rendered
    assert '"futures_product": "NQ"' in rendered
    assert '"etf_symbol": "QQQ"' in rendered
    assert '"change_percent": 0.73' in rendered
    assert '"futures_product": "ES"' in rendered
    assert '"etf_symbol": "SPY"' in rendered
    assert '"change_percent": -0.21' in rendered
    assert rendered.count('"volume": null') == 2
    assert rendered.count('"vwap": null') == 2
    assert '"warning"' not in rendered
    assert '"price"' not in rendered
    assert "KIS" not in rendered
    assert requested == [
        ("http://gateway/api/markets/realtime/prices", {"codes": "QQQ,SPY"}),
    ]


def test_missing_qqq_spy_omits_price_without_second_tier(monkeypatch, caplog):
    requested: list[str] = []

    def fake_get(url, **kwargs):
        del kwargs
        requested.append(url)
        return FakeResponse(
            {
                "source": "ls-redis",
                "quotes": [
                    {"code": "QQQ", "present": False},
                    {"code": "SPY", "present": False},
                ],
            }
        )

    monkeypatch.setattr(us_microstructure, "_OPEN_TRADING_API_BASE_URL", "http://gateway/api")
    monkeypatch.setattr(us_microstructure.requests, "get", fake_get)
    monkeypatch.setattr(us_microstructure, "get_cftc_weekly_positioning", lambda product: None)

    rendered = us_microstructure.get_us_derivatives_context_summary("AAPL", "2026-09-01")

    assert "Price status: unavailable (QQQ LS realtime snapshot is unavailable)." in rendered
    assert "no second-tier or guessed-contract value is used" in rendered
    assert requested == ["http://gateway/api/markets/realtime/prices"]
    assert "omitting the empty price section" in caplog.text


def test_in_house_etf_stale_warning_uses_et_deadzone_weekend_and_holiday(monkeypatch):
    et = ZoneInfo("America/New_York")
    warning = "[Market Closed - Stale Snapshot]"

    assert us_microstructure._in_house_etf_snapshot_warning(
        datetime(2026, 9, 1, 3, 59, tzinfo=et)
    ) == warning
    assert us_microstructure._in_house_etf_snapshot_warning(
        datetime(2026, 9, 1, 4, 0, tzinfo=et)
    ) is None
    assert us_microstructure._in_house_etf_snapshot_warning(
        datetime(2026, 9, 1, 19, 59, tzinfo=et)
    ) is None
    assert us_microstructure._in_house_etf_snapshot_warning(
        datetime(2026, 9, 1, 20, 0, tzinfo=et)
    ) == warning
    assert us_microstructure._in_house_etf_snapshot_warning(
        datetime(2026, 9, 5, 12, 0, tzinfo=et)
    ) == warning
    assert us_microstructure._in_house_etf_snapshot_warning(
        datetime(2026, 9, 7, 12, 0, tzinfo=et)
    ) == warning
    assert us_microstructure._in_house_etf_snapshot_warning(
        datetime(2026, 9, 2, 0, 0, tzinfo=timezone.utc)
    ) == warning

    monkeypatch.setattr(
        us_microstructure,
        "_now_us_equity",
        lambda: datetime(2026, 9, 7, 12, 0, tzinfo=et),
    )
    monkeypatch.setattr(
        us_microstructure,
        "_get_open_trading_api_raw_payload",
        lambda *args, **kwargs: (
            {
                "source": "ls-redis",
                "quotes": [
                    {"code": "QQQ", "present": True, "change_pct": 0.0},
                    {"code": "SPY", "present": True, "change_pct": 0.0},
                ],
            },
            "",
        ),
    )
    payload, error = us_microstructure._get_in_house_etf_payload()
    assert error == ""
    assert payload is not None
    assert payload["warning"] == warning
