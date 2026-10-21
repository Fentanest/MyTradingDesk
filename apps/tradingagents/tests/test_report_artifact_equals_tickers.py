"""Report artifact filenames must accept the ``=`` Yahoo symbols the CLI allows.

Regression: ``cli.utils.is_valid_ticker_input`` lets ``GC=F`` / ``EURUSD=X``
through and ``symbol_utils.normalize_symbol`` actively produces them
(``XAUUSD`` -> ``GC=F``), but ``report_artifacts._TICKER_PATH_RE`` rejected
``=``. Every report section write then raised ValueError and killed the run
mid-analysis. ``dataflows/utils.safe_ticker_component`` already allowed ``=``,
so the two path guards disagreed.
"""

import unittest

import pytest

from cli.utils import is_valid_ticker_input, normalize_ticker_symbol
from tradingagents.dataflows.utils import safe_ticker_component
from tradingagents.report_artifacts import (
    build_indexed_report_artifact_filename,
    build_report_artifact_filename,
    report_artifact_prefix,
)


_CREATED_AT = "2026-07-27 09:30:00"


def _parse_artifact_filename(name: str) -> tuple[str, str, str]:
    """Split ``<date>_<time>_<ticker>_<label><suffix>`` back into its parts.

    The timestamp token itself contains one underscore (``%Y%m%d_%H%M%S``) and
    the ticker charset excludes ``_``, so the round trip is unambiguous.
    """
    date_part, time_part, rest = name.split("_", 2)
    ticker, label = rest.split("_", 1)
    return f"{date_part}_{time_part}", ticker, label


@pytest.mark.unit
class EqualsTickerArtifactNameTests(unittest.TestCase):
    def test_cli_accepts_equals_tickers(self):
        # Guards the premise: these really can reach the report writer.
        self.assertTrue(is_valid_ticker_input("GC=F"))
        self.assertEqual(normalize_ticker_symbol("XAUUSD"), "GC=F")

    def test_futures_ticker_builds_a_filename(self):
        name = build_report_artifact_filename("GC=F", _CREATED_AT, "market", ".md")
        self.assertEqual(name, "20260727_093000_GC=F_market.md")

    def test_forex_ticker_builds_a_filename(self):
        name = build_report_artifact_filename("EURUSD=X", _CREATED_AT, "news", ".md")
        self.assertEqual(name, "20260727_093000_EURUSD=X_news.md")

    def test_indexed_filename_also_accepts_equals(self):
        name = build_indexed_report_artifact_filename("GC=F", _CREATED_AT, 3, "trader", ".md")
        self.assertEqual(name, "03_20260727_093000_GC=F_trader.md")

    def test_filename_round_trips_back_to_the_ticker(self):
        name = build_report_artifact_filename("GC=F", _CREATED_AT, "final decision", ".md")
        stamp, ticker, label = _parse_artifact_filename(name)
        self.assertEqual(stamp, "20260727_093000")
        self.assertEqual(ticker, "GC=F")
        self.assertEqual(label, "final-decision.md")

    def test_same_ticker_always_yields_the_same_name(self):
        first = build_report_artifact_filename("GC=F", _CREATED_AT, "market", ".md")
        second = build_report_artifact_filename("GC=F", _CREATED_AT, "market", ".md")
        self.assertEqual(first, second)
        # And the ticker is embedded verbatim (no lossy slugging that would
        # collide GC=F with a hypothetical GC-F).
        self.assertIn("GC=F", first)
        self.assertNotEqual(
            first, build_report_artifact_filename("GC-F", _CREATED_AT, "market", ".md")
        )

    def test_agrees_with_the_dataflows_path_guard(self):
        for ticker in ("GC=F", "EURUSD=X", "AAPL", "005930.KS", "^GSPC", "BTC-USD"):
            with self.subTest(ticker=ticker):
                self.assertEqual(safe_ticker_component(ticker), ticker)
                self.assertIn(ticker, report_artifact_prefix(ticker, _CREATED_AT))

    def test_traversal_and_separator_characters_stay_rejected(self):
        for bad in ("../etc", "a/b", "a\\b", "a b", "..", "GC=F;rm", "GC=F\n"):
            with self.subTest(bad=bad):
                with self.assertRaises(ValueError):
                    build_report_artifact_filename(bad, _CREATED_AT, "market", ".md")


if __name__ == "__main__":
    unittest.main()


def test_unknown_report_time_is_not_replaced_with_now():
    from tradingagents.report_artifacts import report_timestamp_display, report_timestamp_token

    assert report_timestamp_display(None) == "미확인"
    assert report_timestamp_token("not-a-time") == "unknown-time"
    assert report_timestamp_display("2026-10-21T09:00:00") == "2026-10-21 09:00:00"
