from __future__ import annotations

import json
from datetime import datetime, timezone

from fastapi.testclient import TestClient

from service import app as context_app
from service.providers.adapters import us_cftc


def _tff_row(*, name: str, code: str, as_of: str = "08/18/2026") -> list[str]:
    row = ["0"] * 87
    row[0] = name
    row[1] = "260818"
    row[2] = as_of
    row[3] = code
    row[7] = "234567"
    row[8] = "12000"
    row[9] = "15000"
    row[11] = "123456"
    row[12] = "23456"
    row[14] = "98765"
    row[15] = "87654"
    row[17] = "21000"
    row[18] = "22000"
    row[20] = "210000"
    row[21] = "211000"
    row[22] = "24567"
    row[23] = "23567"
    row[24] = "4567"
    row[25] = "100"
    row[26] = "-200"
    row[28] = "1200"
    row[29] = "-340"
    row[31] = "750"
    row[32] = "-430"
    return row


def _csv_line(row: list[str]) -> str:
    return ",".join(f'"{value}"' for value in row)


def _stale_dual_product_cache(observed_at: datetime) -> dict[str, object]:
    return {
        "fetched_at_utc": observed_at.isoformat(),
        "expires_at_utc": observed_at.isoformat(),
        "rows": {
            product: {
                "product_code": product,
                "market_name": contract["market_name"],
                "contract_market_code": contract["contract_market_code"],
                "as_of_date": "2026-08-18",
            }
            for product, contract in us_cftc._CFTC_CONTRACTS.items()
        },
    }


def test_parse_tff_selects_exact_standard_emini_contracts_and_rejects_micro():
    text = "\n".join(
        [
            _csv_line(
                _tff_row(
                    name="NASDAQ MINI - CHICAGO MERCANTILE EXCHANGE",
                    code="209742",
                )
            ),
            _csv_line(
                _tff_row(
                    name="MICRO E-MINI NASDAQ-100 - CHICAGO MERCANTILE EXCHANGE",
                    code="209747",
                )
            ),
            _csv_line(
                _tff_row(
                    name="E-MINI S&P 500 - CHICAGO MERCANTILE EXCHANGE",
                    code="13874A",
                )
            ),
        ]
    )

    rows = us_cftc.parse_tff_futures_only(text)

    assert set(rows) == {"NQ", "ES"}
    assert rows["NQ"]["contract_market_code"] == "209742"
    assert rows["ES"]["contract_market_code"] == "13874A"
    assert rows["NQ"]["open_interest_all"] == 234567
    assert rows["NQ"]["change_asset_manager_short"] == -340


def test_cache_expiry_tracks_next_friday_release_after_current_report():
    rows = {
        "NQ": {"as_of_date": "2026-08-18"},
        "ES": {"as_of_date": "2026-08-18"},
    }
    now = datetime(2026, 8, 20, 12, 0, tzinfo=timezone.utc)

    expiry = us_cftc._cache_expiry(rows, now)

    assert expiry.isoformat() == "2026-08-21T19:45:00+00:00"


def test_expired_cache_is_cache_only_without_explicit_refresh(monkeypatch, tmp_path):
    cache_path = tmp_path / "tff-current.json"
    cache_path.write_text(
        json.dumps(
            {
                "fetched_at_utc": "2026-08-20T12:00:00+00:00",
                "expires_at_utc": "2026-08-21T19:45:00+00:00",
                "rows": {
                    "NQ": {
                        "product_code": "NQ",
                        "market_name": "NASDAQ MINI - CHICAGO MERCANTILE EXCHANGE",
                        "contract_market_code": "209742",
                        "as_of_date": "2026-08-18",
                    }
                },
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(us_cftc, "_cache_path", lambda: cache_path)
    audit_path = tmp_path / "cftc-audit.jsonl"
    monkeypatch.setattr(us_cftc, "_audit_path", lambda: audit_path)
    monkeypatch.setattr(
        us_cftc,
        "_fetch_current",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("default cache consumer must not reach CFTC")
        ),
    )

    result = us_cftc.get_cftc_weekly_positioning(
        "NQ",
        now_utc=datetime(2026, 8, 22, 12, 0, tzinfo=timezone.utc),
    )

    assert result is not None
    assert result["cache_status"] == "stale"
    assert result["cadence"] == "weekly"
    audit = json.loads(audit_path.read_text(encoding="utf-8").splitlines()[-1])
    assert audit["outcome"] == "skipped"
    assert audit["result"] == "refresh_not_admitted"
    assert audit["actual_external_contact"] is False


def test_explicit_refresh_admission_updates_cache(monkeypatch, tmp_path):
    cache_path = tmp_path / "tff-current.json"
    audit_path = tmp_path / "cftc-audit.jsonl"
    state_path = tmp_path / "cftc-state.json"
    monkeypatch.setattr(us_cftc, "_cache_path", lambda: cache_path)
    monkeypatch.setattr(us_cftc, "_audit_path", lambda: audit_path)
    monkeypatch.setattr(us_cftc, "_refresh_state_path", lambda: state_path)
    observed_at = datetime(2026, 8, 28, 20, 0, tzinfo=timezone.utc)
    calls: list[str] = []

    def fake_fetch(now_utc, *, origin):
        calls.append(origin)
        return {
            "fetched_at_utc": now_utc.isoformat(),
            "expires_at_utc": "2026-09-04T19:45:00+00:00",
            "rows": {
                "NQ": {
                    "product_code": "NQ",
                    "market_name": "NASDAQ MINI - CHICAGO MERCANTILE EXCHANGE",
                    "contract_market_code": "209742",
                    "as_of_date": "2026-08-25",
                },
                "ES": {
                    "product_code": "ES",
                    "market_name": "E-MINI S&P 500 - CHICAGO MERCANTILE EXCHANGE",
                    "contract_market_code": "13874A",
                    "as_of_date": "2026-08-25",
                },
            },
        }

    monkeypatch.setattr(us_cftc, "_fetch_current", fake_fetch)
    result = us_cftc.get_cftc_weekly_positioning(
        "NQ",
        now_utc=observed_at,
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )

    assert calls == ["isolated_probe:test"]
    assert result is not None and result["cache_status"] == "fresh"
    assert result["publication_status"] == "ok"
    assert result["expected_as_of"] == "2026-08-25"
    assert (
        json.loads(cache_path.read_text(encoding="utf-8"))["rows"]["ES"]["product_code"]
        == "ES"
    )


def test_publication_delayed_is_structured_capped_and_shared_by_products(
    monkeypatch, tmp_path
):
    cache_path = tmp_path / "tff-current.json"
    state_path = tmp_path / "cftc-state.json"
    monkeypatch.setattr(us_cftc, "_cache_path", lambda: cache_path)
    monkeypatch.setattr(us_cftc, "_refresh_state_path", lambda: state_path)
    observed_at = datetime(2026, 8, 28, 20, 0, tzinfo=timezone.utc)
    calls: list[str] = []

    def delayed_fetch(now_utc, *, origin):
        calls.append(origin)
        rows = {
            product: {
                "product_code": product,
                "market_name": contract["market_name"],
                "contract_market_code": contract["contract_market_code"],
                "as_of_date": "2026-08-18",
                "open_interest_all": 100,
                "asset_manager_long": 60,
                "asset_manager_short": 40,
                "leveraged_funds_long": 30,
                "leveraged_funds_short": 50,
            }
            for product, contract in us_cftc._CFTC_CONTRACTS.items()
        }
        return {
            "fetched_at_utc": now_utc.isoformat(),
            "expires_at_utc": (now_utc + us_cftc.timedelta(minutes=30)).isoformat(),
            "rows": rows,
        }

    monkeypatch.setattr(us_cftc, "_fetch_current", delayed_fetch)
    nq = us_cftc.get_cftc_weekly_positioning(
        "NQ",
        now_utc=observed_at,
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )
    es = us_cftc.get_cftc_weekly_positioning(
        "ES", now_utc=observed_at, allow_refresh=False, refresh_origin="cache_consumer"
    )

    assert calls == ["isolated_probe:test"]
    assert nq and es
    assert nq["publication_status"] == "publication_delayed"
    assert nq["expected_as_of"] == "2026-08-25"
    assert nq["received_as_of"] == "2026-08-18"
    assert es["cache_status"] == "publication_delayed"
    assert nq["position_metrics"]["asset_manager"]["net_contracts"] == 20
    state = json.loads(state_path.read_text(encoding="utf-8"))
    assert state["delayed_attempts"] == 1
    assert state["release_id"] == "tff-futures-only:2026-08-25"

    state["delayed_attempts"] = 12
    state["next_eligible_at_utc"] = observed_at.isoformat()
    state_path.write_text(json.dumps(state), encoding="utf-8")
    cache = json.loads(cache_path.read_text(encoding="utf-8"))
    cache["expires_at_utc"] = observed_at.isoformat()
    cache_path.write_text(json.dumps(cache), encoding="utf-8")
    exhausted = us_cftc.get_cftc_weekly_positioning(
        "NQ",
        now_utc=observed_at + us_cftc.timedelta(seconds=1),
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )
    assert calls == ["isolated_probe:test"]
    assert (
        exhausted and exhausted["publication_status"] == "publication_delayed_exhausted"
    )


def test_cftc_transport_attempt_is_recorded_as_sent(monkeypatch, tmp_path):
    audit_path = tmp_path / "cftc-audit.jsonl"
    monkeypatch.setattr(us_cftc, "_audit_path", lambda: audit_path)
    text = "\n".join(
        [
            _csv_line(
                _tff_row(
                    name="NASDAQ MINI - CHICAGO MERCANTILE EXCHANGE",
                    code="209742",
                )
            ),
            _csv_line(
                _tff_row(
                    name="E-MINI S&P 500 - CHICAGO MERCANTILE EXCHANGE",
                    code="13874A",
                )
            ),
        ]
    )

    class Response:
        ok = True
        status_code = 200

        def __init__(self, body: str):
            self.text = body

        def raise_for_status(self):
            return None

    monkeypatch.setattr(us_cftc.requests, "get", lambda *args, **kwargs: Response(text))
    payload = us_cftc._fetch_current(
        datetime(2026, 8, 26, 10, 0, tzinfo=timezone.utc),
        origin="isolated_probe:test",
    )

    assert set(payload["rows"]) == {"NQ", "ES"}
    audit = json.loads(audit_path.read_text(encoding="utf-8").splitlines()[-1])
    assert audit["outcome"] == "sent"
    assert audit["status_code"] == 200
    assert audit["actual_external_contact"] is True


def test_cftc_403_closes_persistent_source_gate_without_fixed_cooldown(
    monkeypatch, tmp_path
):
    observed_at = datetime(2026, 8, 28, 20, 0, tzinfo=timezone.utc)
    cache_path = tmp_path / "tff-current.json"
    state_path = tmp_path / "cftc-state.json"
    audit_path = tmp_path / "cftc-audit.jsonl"
    cache_path.write_text(
        json.dumps(_stale_dual_product_cache(observed_at)), encoding="utf-8"
    )
    monkeypatch.setattr(us_cftc, "_cache_path", lambda: cache_path)
    monkeypatch.setattr(us_cftc, "_refresh_state_path", lambda: state_path)
    monkeypatch.setattr(us_cftc, "_audit_path", lambda: audit_path)
    calls: list[str] = []

    def blocked_fetch(now_utc, *, origin):
        calls.append(origin)
        raise us_cftc.CFTCSourceError("source_blocked", status_code=403)

    monkeypatch.setattr(us_cftc, "_fetch_current", blocked_fetch)
    first = us_cftc.get_cftc_weekly_positioning(
        "NQ",
        now_utc=observed_at,
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )
    second = us_cftc.get_cftc_weekly_positioning(
        "NQ",
        now_utc=observed_at + us_cftc.timedelta(hours=48),
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )

    assert calls == ["isolated_probe:test"]
    assert first and first["publication_status"] == "source_blocked"
    assert first["cache_status"] == "stale_fallback"
    assert second and second["publication_status"] == "source_blocked"
    state = json.loads(state_path.read_text(encoding="utf-8"))
    assert state["next_eligible_at_utc"] == ""
    assert (
        json.loads(audit_path.read_text(encoding="utf-8").splitlines()[-1])["outcome"]
        == "skipped"
    )


def test_cftc_429_honors_retry_after_before_another_send(monkeypatch, tmp_path):
    observed_at = datetime(2026, 8, 28, 20, 0, tzinfo=timezone.utc)
    cache_path = tmp_path / "tff-current.json"
    state_path = tmp_path / "cftc-state.json"
    audit_path = tmp_path / "cftc-audit.jsonl"
    cache_path.write_text(
        json.dumps(_stale_dual_product_cache(observed_at)), encoding="utf-8"
    )
    monkeypatch.setattr(us_cftc, "_cache_path", lambda: cache_path)
    monkeypatch.setattr(us_cftc, "_refresh_state_path", lambda: state_path)
    monkeypatch.setattr(us_cftc, "_audit_path", lambda: audit_path)
    calls: list[str] = []

    def throttled_fetch(now_utc, *, origin):
        calls.append(origin)
        raise us_cftc.CFTCSourceError(
            "source_throttled", status_code=429, retry_after_seconds=120
        )

    monkeypatch.setattr(us_cftc, "_fetch_current", throttled_fetch)
    first = us_cftc.get_cftc_weekly_positioning(
        "NQ",
        now_utc=observed_at,
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )
    blocked = us_cftc.get_cftc_weekly_positioning(
        "ES",
        now_utc=observed_at + us_cftc.timedelta(seconds=119),
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )
    retried = us_cftc.get_cftc_weekly_positioning(
        "ES",
        now_utc=observed_at + us_cftc.timedelta(seconds=121),
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )

    assert first and blocked and retried
    assert calls == ["isolated_probe:test", "isolated_probe:test"]
    assert blocked["publication_status"] == "source_throttled_backoff"
    assert retried["publication_status"] == "source_throttled"


def test_cftc_transport_failures_exhaust_after_three_actual_attempts(
    monkeypatch, tmp_path
):
    observed_at = datetime(2026, 8, 28, 20, 0, tzinfo=timezone.utc)
    cache_path = tmp_path / "tff-current.json"
    state_path = tmp_path / "cftc-state.json"
    audit_path = tmp_path / "cftc-audit.jsonl"
    cache_path.write_text(
        json.dumps(_stale_dual_product_cache(observed_at)), encoding="utf-8"
    )
    monkeypatch.setattr(us_cftc, "_cache_path", lambda: cache_path)
    monkeypatch.setattr(us_cftc, "_refresh_state_path", lambda: state_path)
    monkeypatch.setattr(us_cftc, "_audit_path", lambda: audit_path)
    calls: list[str] = []

    def failed_fetch(now_utc, *, origin):
        calls.append(origin)
        raise us_cftc.CFTCSourceError("source_transport_error")

    monkeypatch.setattr(us_cftc, "_fetch_current", failed_fetch)
    for offset in (0, 61, 182):
        result = us_cftc.get_cftc_weekly_positioning(
            "NQ",
            now_utc=observed_at + us_cftc.timedelta(seconds=offset),
            allow_refresh=True,
            refresh_origin="isolated_probe:test",
        )
        assert result
    exhausted = us_cftc.get_cftc_weekly_positioning(
        "NQ",
        now_utc=observed_at + us_cftc.timedelta(hours=1),
        allow_refresh=True,
        refresh_origin="isolated_probe:test",
    )

    assert calls == ["isolated_probe:test"] * 3
    assert exhausted and exhausted["publication_status"] == "source_error_exhausted"
    assert exhausted["cache_status"] == "stale_fallback"


def test_cftc_ops_refresh_requires_explicit_isolated_admission(monkeypatch):
    calls: list[tuple[str, bool, str, bool]] = []

    def fake_positioning(
        product, *, allow_refresh=False, refresh_origin="", reset_source_gate=False
    ):
        calls.append((product, allow_refresh, refresh_origin, reset_source_gate))
        return {"product_code": product, "cache_status": "fresh"}

    monkeypatch.setattr(context_app, "get_cftc_weekly_positioning", fake_positioning)
    client = TestClient(context_app.create_app())
    denied = client.post(
        "/api/ops/cftc/refresh",
        json={
            "product_code": "NQ",
            "origin": "bundle",
            "confirm_external_contact": True,
        },
    )
    assert denied.status_code == 403
    assert calls == []

    unconfirmed = client.post(
        "/api/ops/cftc/refresh",
        json={
            "product_code": "NQ",
            "origin": "isolated_probe:operator-approved",
            "confirm_external_contact": False,
        },
    )
    assert unconfirmed.status_code == 403
    assert calls == []

    invalid_product = client.post(
        "/api/ops/cftc/refresh",
        json={
            "product_code": "YM",
            "origin": "isolated_probe:operator-approved",
            "confirm_external_contact": True,
        },
    )
    assert invalid_product.status_code == 400
    assert calls == []

    admitted = client.post(
        "/api/ops/cftc/refresh",
        json={
            "product_code": "NQ",
            "origin": "isolated_probe:operator-approved",
            "confirm_external_contact": True,
        },
    )
    assert admitted.status_code == 200
    assert calls == [("NQ", True, "isolated_probe:operator-approved", False)]
