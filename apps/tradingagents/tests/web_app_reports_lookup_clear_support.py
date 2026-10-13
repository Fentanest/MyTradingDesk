from __future__ import annotations


class DummyReportLookupClearMixin:
    def lookup_reports(self, ticker: str, analysis_date=None, limit=5):
        return {
            "query": {"ticker": ticker, "analysis_date": analysis_date},
            "count": 1,
            "items": [
                {
                    "run_id": "run-1",
                    "ticker": ticker,
                    "variables": {},
                    "structured_report_available": True,
                }
            ],
        }

    def clear_checkpoints(self):
        return 3

    def clear_saved_reports(self):
        return {
            "cleared_runs": 4,
            "cleared_structured_reports": 2,
            "removed_roots": 2,
        }
