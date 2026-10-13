from __future__ import annotations

from datetime import UTC, datetime
import traceback

import pytest

from service.providers.adapters import us_finnhub


def test_finnhub_get_distinguishes_plan_and_rate_limit(monkeypatch):
    class Response:
        def __init__(self, status_code):
            self.status_code = status_code

        def raise_for_status(self):
            raise AssertionError("classified responses must not use generic error")

    monkeypatch.setenv("FINNHUB_API_KEY", "test")
    monkeypatch.setattr(us_finnhub.requests, "get", lambda *args, **kwargs: Response(403))
    with pytest.raises(us_finnhub.FinnhubPlanError):
        us_finnhub._get("/stock/lobbying", {"symbol": "AAPL"})

    monkeypatch.setattr(us_finnhub.requests, "get", lambda *args, **kwargs: Response(429))
    with pytest.raises(us_finnhub.FinnhubRateLimitError):
        us_finnhub._get("/stock/lobbying", {"symbol": "AAPL"})


@pytest.mark.parametrize("failure_kind", ("http", "connection"))
def test_finnhub_request_errors_never_expose_token_in_exception_render_or_traceback(
    monkeypatch,
    failure_kind,
):
    secret = "fake-secret-token-for-regression"
    leaked_url = f"https://finnhub.io/api/v1/company-news?symbol=AAPL&token={secret}"
    monkeypatch.setenv("FINNHUB_API_KEY", secret)

    if failure_kind == "http":
        response = us_finnhub.requests.Response()
        response.status_code = 500
        response.url = leaked_url
        response.request = us_finnhub.requests.Request("GET", leaked_url).prepare()
        monkeypatch.setattr(us_finnhub.requests, "get", lambda *args, **kwargs: response)
    else:
        def fail_connection(*args, **kwargs):
            raise us_finnhub.requests.ConnectionError(f"connection failed: {leaked_url}")

        monkeypatch.setattr(us_finnhub.requests, "get", fail_connection)

    safe_error = None
    formatted_traceback = ""
    try:
        us_finnhub._request_payload("/company-news", {"symbol": "AAPL"})
    except us_finnhub.FinnhubRequestError as exc:
        safe_error = exc
        formatted_traceback = traceback.format_exc()

    assert safe_error is not None
    assert "/company-news" in str(safe_error)
    assert secret not in str(safe_error)
    assert "token=" not in str(safe_error)
    assert secret not in formatted_traceback
    assert "token=" not in formatted_traceback

    def raise_safe_error(*args, **kwargs):
        raise safe_error

    monkeypatch.setattr(us_finnhub, "_get", raise_safe_error)
    rendered = us_finnhub.get_finnhub_company_news(
        "AAPL", "2026-08-23", "2026-08-24"
    )
    assert secret not in rendered
    assert "token=" not in rendered


def test_finnhub_broker_reports_renders_recommendations_and_earnings(monkeypatch):
    def fake_get(path, params):
        if path == "/stock/recommendation":
            return [{"period": "2026-08-01", "strongBuy": 8, "buy": 12, "hold": 4, "sell": 1, "strongSell": 0}]
        assert path == "/stock/earnings"
        return [{"period": "2026-06-30", "actual": 1.2, "estimate": 1.0, "surprisePercent": 20}]

    monkeypatch.setattr(us_finnhub, "_get", fake_get)
    rendered = us_finnhub.get_finnhub_broker_reports("aapl")

    assert "Finnhub 애널리스트 추천·실적 서프라이즈 — AAPL" in rendered
    assert "strongBuy=8" in rendered
    assert "surprisePercent=20" in rendered


def test_finnhub_overview_combines_profile_and_metric(monkeypatch):
    def fake_get(path, params):
        if path == "/stock/profile2":
            return {"name": "NVIDIA Corporation", "exchange": "NASDAQ", "finnhubIndustry": "Semiconductors"}
        assert path == "/stock/metric"
        return {"metric": {"peTTM": 42.5, "beta": 1.7}}

    monkeypatch.setattr(us_finnhub, "_get", fake_get)
    rendered = us_finnhub.get_finnhub_company_overview("nvda")

    assert "NVIDIA Corporation" in rendered
    assert "Semiconductors" in rendered
    assert "PE Ratio (TTM): 42.5" in rendered


def test_finnhub_company_and_global_news_use_utc_and_date_filter(monkeypatch):
    inside = int(datetime(2026, 8, 20, 12, tzinfo=UTC).timestamp())
    outside = int(datetime(2026, 8, 1, 12, tzinfo=UTC).timestamp())

    def fake_get(path, params):
        if path == "/company-news":
            return [{"headline": "AI demand", "source": "Reuters", "datetime": inside, "url": "https://example.com/a", "summary": "Strong demand"}]
        assert path == "/news"
        return [
            {"headline": "Fed outlook", "source": "Bloomberg", "datetime": inside},
            {"headline": "Old item", "source": "Wire", "datetime": outside},
        ]

    monkeypatch.setattr(us_finnhub, "_get", fake_get)
    company = us_finnhub.get_finnhub_company_news("NVDA", "2026-08-19", "2026-08-20")
    global_news = us_finnhub.get_finnhub_global_news("2026-08-20", look_back_days=7)

    assert "2026-08-20T12:00:00+00:00" in company
    assert "Fed outlook" in global_news
    assert "Old item" not in global_news


def test_finnhub_alt_data_keeps_empty_separate_from_endpoint_error(monkeypatch):
    def fake_get(path, params):
        if path == "/stock/lobbying":
            return []
        if path == "/stock/usa-spending":
            raise us_finnhub.FinnhubPlanError("plan")
        return []

    monkeypatch.setattr(us_finnhub, "_get", fake_get)
    rendered = us_finnhub.fetch_alt_data("AAPL", "2026-08-20")

    assert "조회 성공, 해당 기간 자료 없음" in rendered
    assert "unavailable (plan)" in rendered
