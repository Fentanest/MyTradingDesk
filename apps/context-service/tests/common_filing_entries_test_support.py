from __future__ import annotations

from common_filing_entries_diagnostic_block_support import (
    build_common_filing_diagnostic_blocks,
)
from common_filing_entries_report_block_support import build_common_filing_report_blocks
from service.providers.common import extract_filing_entries


def extract_common_filing_entries():
    return extract_filing_entries(
        build_common_filing_report_blocks() + build_common_filing_diagnostic_blocks()
    )
