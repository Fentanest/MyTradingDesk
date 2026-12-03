"""US default dates follow ET, including the UTC/KST date boundary."""
from datetime import UTC, datetime

import pytest

from service.providers.adapters import _clock, us_finnhub
from service.providers.adapters import statement_history_us_sec as sec


@pytest.fixture(params=[(20, 16), (21, 0)], ids=["0130-KST", "0930-KST"])
def fixed_clock(monkeypatch, request):
    class FixedDatetime(datetime):
        @classmethod
        def now(cls, tz=None):
            instant = datetime(2026, 10, *request.param, 30, tzinfo=UTC)
            return instant.astimezone(tz) if tz else instant.replace(tzinfo=None)
    monkeypatch.setattr(_clock, "datetime", FixedDatetime)


def test_finnhub_default_date_is_et_and_explicit_date_wins(fixed_clock):
    assert us_finnhub._date_window(None, days=1) == ("2026-10-19", "2026-10-20")
    assert us_finnhub._date_window("2026-10-21", days=1) == ("2026-10-20", "2026-10-21")


def test_sec_default_cutoff_is_et_and_explicit_date_wins(fixed_clock, monkeypatch):
    cutoffs = []
    monkeypatch.setattr(sec, "_resolve_company_meta", lambda _, **kwargs: {"cik": "123"})
    monkeypatch.setattr(sec, "_request_companyfacts", lambda _: {})
    build_frames = sec._build_frames

    def capture_build_frames(payload, period, cutoff):
        cutoffs.append(cutoff)
        return build_frames(payload, period, cutoff)

    monkeypatch.setattr(sec, "_build_frames", capture_build_frames)
    monkeypatch.setattr(sec, "_finnhub_aux_diagnostics", lambda *args: {})
    sec.get_us_sec_dataframes("AAPL")
    sec.get_us_sec_dataframes("AAPL", "2026-10-21")
    assert cutoffs == ["2026-10-20", "2026-10-20", "2026-10-21", "2026-10-21"]
