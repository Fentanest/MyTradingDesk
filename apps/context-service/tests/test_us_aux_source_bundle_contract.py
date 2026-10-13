from __future__ import annotations

from service.providers import us as us_provider
from service.providers.common import SourceBlockResult

from us_bundle_contract_test_support import install_us_bundle_contract_fakes


def _unavailable_prediction(reason: str) -> SourceBlockResult:
    topics = {
        "next_fomc": {"status": "unavailable", "price_source": None, "block": reason, "fetched_at": None},
        "annual_cuts": {"status": "unavailable", "price_source": None, "block": reason, "fetched_at": None},
    }
    return SourceBlockResult(block=reason, status="unavailable", metadata={"topics": topics})


def test_structured_prediction_topics_reach_final_bundle(monkeypatch):
    install_us_bundle_contract_fakes(monkeypatch)

    bundle = us_provider.build_us_bundle("NVDA", "2026-05-23")
    news = bundle["analyst_blocks"]["news"]

    assert news["prediction_markets_status"] == "ok"
    assert news["prediction_markets_topics"]["next_fomc"]["price_source"] == "clob"
    assert news["rate_expectations_metadata"]["quote_source"] == "yfinance"


def test_auxiliary_unavailable_results_do_not_degrade_news_or_bundle(monkeypatch):
    install_us_bundle_contract_fakes(monkeypatch)
    monkeypatch.setattr(us_provider, "fetch_fed_prediction_markets", lambda *args, **kwargs: _unavailable_prediction("no market"))
    monkeypatch.setattr(
        us_provider,
        "fetch_fed_funds_curve",
        lambda *args, **kwargs: SourceBlockResult(
            block="no curve", status="unavailable", metadata={"quote_source": "yfinance", "contracts": []}
        ),
    )

    bundle = us_provider.build_us_bundle("NVDA", "2026-05-23")

    assert bundle["status"] == "ok"
    assert bundle["source_status"]["news"] == "ok"
    assert bundle["analyst_blocks"]["news"]["prediction_markets_status"] == "unavailable"
    assert bundle["analyst_blocks"]["news"]["rate_expectations_status"] == "unavailable"


def test_auxiliary_exceptions_leave_warnings_but_do_not_degrade_bundle(monkeypatch):
    install_us_bundle_contract_fakes(monkeypatch)
    monkeypatch.setattr(
        us_provider,
        "fetch_fed_prediction_markets",
        lambda *args, **kwargs: (_ for _ in ()).throw(RuntimeError("gamma down")),
    )
    monkeypatch.setattr(
        us_provider,
        "fetch_fed_funds_curve",
        lambda *args, **kwargs: (_ for _ in ()).throw(RuntimeError("yahoo down")),
    )

    bundle = us_provider.build_us_bundle("NVDA", "2026-05-23")
    topics = bundle["analyst_blocks"]["news"]["prediction_markets_topics"]

    assert bundle["status"] == "ok"
    assert bundle["source_status"]["news"] == "ok"
    assert any("prediction_markets source failed" in warning for warning in bundle["warnings"])
    assert any("rate_expectations source failed" in warning for warning in bundle["warnings"])
    assert all(value["status"] == "unavailable" for value in topics.values())
    assert all(value["price_source"] is None for value in topics.values())
