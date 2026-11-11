from __future__ import annotations

from pathlib import Path


TESTS_DIR = Path(__file__).resolve().parent

DOCUMENT_REQUIRED_SMOKE_IDS = {
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m",
}

SMOKE_ANCHOR_TEST_FILES = {
    "document_core": TESTS_DIR / "test_intraday_document_core_coverage.py",
    "recommended_bundle": TESTS_DIR / "test_intraday_document_recommended_bundle_coverage.py",
    "smoke_end_to_end": TESTS_DIR / "test_intraday_document_smoke_set_end_to_end.py",
    "smoke_manifest": TESTS_DIR / "test_intraday_document_smoke_manifest_coverage.py",
}
