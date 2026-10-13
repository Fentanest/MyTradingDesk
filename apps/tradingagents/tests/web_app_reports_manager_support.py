from pathlib import Path

from .web_app_reports_export_support import DummyReportExportMixin
from .web_app_reports_lookup_clear_support import DummyReportLookupClearMixin


class DummyManager(DummyReportLookupClearMixin, DummyReportExportMixin):
    def __init__(self, markdown_path: Path, docx_path: Path):
        self.markdown_path = markdown_path
        self.docx_path = docx_path
