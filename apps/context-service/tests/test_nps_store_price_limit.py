from __future__ import annotations

from types import SimpleNamespace

from service import nps_store


class _Response:
    def raise_for_status(self) -> None:
        return None

    def json(self) -> dict[str, object]:
        return {"quotes": [{"code": "005930", "price": 12345, "present": True}]}


def test_prices_are_primed_with_one_ls_bulk_request(monkeypatch, tmp_path) -> None:
    seen: dict[str, object] = {}

    monkeypatch.setattr(
        nps_store,
        "get_settings",
        lambda: SimpleNamespace(
            open_trading_api_base_url="http://api-gateway:2997",
            data_root=str(tmp_path),
        ),
    )

    def fake_get(url, *, params, timeout):
        seen.update(url=url, params=params, timeout=timeout)
        return _Response()

    monkeypatch.setattr(nps_store.requests, "get", fake_get)

    latest_close = nps_store._make_price_fn("20260824")
    latest_close.prepare(["005930"])  # type: ignore[attr-defined]
    assert latest_close("005930") == 12345.0
    assert seen["params"] == {
        "codes": "005930",
        "market": "UN",
    }
