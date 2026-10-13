"""Broker-action / recommendation rendering must match the live yfinance schema.

Two regressions, both of which sent placeholder-only text to the LLM:

* ``upgrades_downgrades`` has an index named ``GradeDate``, so after
  ``reset_index()`` the ``Date`` column the code read never existed and every
  row rendered ``- None: ...``.
* ``recommendations`` is the ``recommendationTrend`` aggregate
  (period/strongBuy/buy/hold/sell/strongSell over a RangeIndex), so reading
  ``Firm`` / ``To Grade`` / ``Action`` produced
  ``- 0: firm=None | to=None | from=None | action=None`` for every row.
"""

import unittest

import pandas as pd
import pytest

from tradingagents.dataflows.advanced_market_data import (
    get_broker_reports,
    get_institutional_broker_flow,
)

from .advanced_market_yfinance_test_support import (
    holders_frame,
    legacy_recommendations_frame,
    patched_ticker,
    recommendation_trend_frame,
    upgrades_downgrades_frame,
)


@pytest.mark.unit
class BrokerActionRenderingTests(unittest.TestCase):
    def test_grade_date_is_rendered_instead_of_none(self):
        with patched_ticker(
            upgrades=upgrades_downgrades_frame(),
            institutional=holders_frame(),
        ):
            report = get_institutional_broker_flow("AAPL")

        self.assertIn("### Recent broker actions", report)
        self.assertIn("2026-07-23 17:45:07", report)
        self.assertIn("Morgan Stanley", report)
        self.assertIn("to=Overweight", report)
        self.assertIn("from=Equal-Weight", report)

    def test_price_target_transition_is_included_when_present(self):
        with patched_ticker(upgrades=upgrades_downgrades_frame()):
            report = get_institutional_broker_flow("AAPL")
        self.assertIn("target=360.0 -> 400.0", report)

    def test_zero_prior_price_target_renders_as_unset(self):
        # yfinance reports a newly initiated coverage as priorPriceTarget=0.0;
        # printing it verbatim would claim the analyst moved a $0 target.
        with patched_ticker(upgrades=upgrades_downgrades_frame()):
            report = get_institutional_broker_flow("AAPL")
        self.assertIn("target=- -> 250.0", report)
        self.assertNotIn("target=0.0", report)

    def test_no_none_placeholders_leak_into_the_report(self):
        with patched_ticker(
            upgrades=upgrades_downgrades_frame(),
            recommendations=recommendation_trend_frame(),
            institutional=holders_frame(),
        ):
            report = get_institutional_broker_flow("AAPL")
        self.assertNotIn("None", report)
        self.assertNotIn("firm=-", report)

    def test_recommendation_trend_counts_are_rendered(self):
        with patched_ticker(recommendations=recommendation_trend_frame()):
            report = get_institutional_broker_flow("AAPL")

        self.assertIn("### Analyst recommendation trend", report)
        self.assertIn("0m", report)
        self.assertIn("strongBuy=6", report)
        self.assertIn("hold=14", report)
        self.assertIn("strongSell=2", report)
        # The legacy per-firm wording must not appear for the trend schema.
        self.assertNotIn("firm=", report)

    def test_legacy_per_firm_recommendations_still_render(self):
        with patched_ticker(recommendations=legacy_recommendations_frame()):
            report = get_institutional_broker_flow("AAPL")
        self.assertIn("Barclays", report)
        self.assertIn("to=Overweight", report)

    def test_empty_tables_omit_their_sections_entirely(self):
        empty_upgrades = upgrades_downgrades_frame().iloc[0:0]
        with patched_ticker(upgrades=empty_upgrades, institutional=holders_frame()):
            report = get_institutional_broker_flow("AAPL")
        self.assertNotIn("### Recent broker actions", report)
        self.assertIn("Institutional holders", report)

    def test_all_null_rows_omit_their_section(self):
        blank = pd.DataFrame(
            {"Firm": [None], "ToGrade": [None], "FromGrade": [None], "Action": [None]},
            index=pd.DatetimeIndex(["2026-07-23"], name="GradeDate"),
        )
        with patched_ticker(upgrades=blank, institutional=holders_frame()):
            report = get_institutional_broker_flow("AAPL")
        self.assertNotIn("### Recent broker actions", report)

    def test_no_tables_at_all_reports_unavailable(self):
        with patched_ticker():
            report = get_institutional_broker_flow("AAPL")
        self.assertIn("unavailable", report)


@pytest.mark.unit
class BrokerReportFallbackRenderingTests(unittest.TestCase):
    """``get_broker_reports`` renders the same two tables on its US branch."""

    def test_us_fallback_uses_the_live_schema(self):
        with patched_ticker(
            upgrades=upgrades_downgrades_frame(),
            recommendations=recommendation_trend_frame(),
        ):
            report = get_broker_reports("AAPL")

        self.assertIn("2026-07-23 17:45:07", report)
        self.assertIn("Morgan Stanley", report)
        self.assertIn("strongBuy=6", report)
        self.assertNotIn("None", report)

    def test_us_fallback_omits_empty_sections(self):
        with patched_ticker():
            report = get_broker_reports("AAPL")
        self.assertNotIn("### Recent broker actions", report)
        self.assertNotIn("### Analyst recommendation trend", report)
        self.assertIn("US broker research coverage", report)


if __name__ == "__main__":
    unittest.main()
