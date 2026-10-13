from __future__ import annotations

from common_market_summary_derivatives_block_support import (
    build_sample_derivatives_block,
)
from common_market_summary_short_loan_block_support import (
    build_sample_short_loan_block,
)
from common_market_summary_snapshot_block_support import (
    build_sample_official_snapshot_block,
)
from service.providers.common import build_market_summary_cards


def build_sample_market_summary_cards():
    return build_market_summary_cards(
        "kr",
        {
            "official_snapshot_block": build_sample_official_snapshot_block(),
            "short_loan_summary": build_sample_short_loan_block(),
            "derivatives_summary": build_sample_derivatives_block(),
        },
    )
