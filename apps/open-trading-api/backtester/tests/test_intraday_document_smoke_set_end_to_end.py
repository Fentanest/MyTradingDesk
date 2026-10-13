from __future__ import annotations

import json
from pathlib import Path

from intraday_validation_test_support import assert_intraday_watch_bot_metadata


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEMPLATES_DIR = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental"

DOCUMENT_REQUIRED_SMOKE_SET = {
    "3m_bb_volume_breakout": "bb_volume_breakout_3m",
    "3m_opening_range_reclaim": "opening_range_reclaim_3m",
    "15m_ma20_stoch_pullback": "ma20_stoch_pullback_15m",
    "15m_orb_supercycle_trail": "orb_supercycle_trail_15m",
}




def test_document_required_smoke_bundle_is_wired_end_to_end() -> None:
    document_text = DOCUMENT_PATH.read_text(encoding="utf-8")

    for alias, strategy_id in DOCUMENT_REQUIRED_SMOKE_SET.items():
        assert alias in document_text, f"document alias missing: {alias}"
        assert strategy_id in document_text, f"document concrete id missing: {strategy_id}"
        assert (TEMPLATES_DIR / f"{strategy_id}.kis.yaml").exists(), (
            f"template missing for document smoke strategy: {strategy_id}"
        )
        assert_intraday_watch_bot_metadata(strategy_id)
