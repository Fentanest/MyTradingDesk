from __future__ import annotations


class DummyReportExportMixin:
    def get_report_file(self, run_id: str):
        return self.markdown_path if run_id == "run-1" else None

    def get_report_docx_file(self, run_id: str):
        return self.docx_path if run_id == "run-1" else None

    def get_structured_report(self, run_id: str):
        if run_id != "run-1":
            return None
        return {
            "ticker": "005930",
            "analysis_date": "2026-05-24",
            "trade_plan": {"entry_price": 81500.0, "stop_loss": 77000.0},
        }
