from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
TEST_ROOT = REPO_ROOT / "apps" / "open-trading-api" / "backtester" / "tests"
RECOMMENDED_BUNDLE_COVERAGE_PATH = (
    TEST_ROOT / "test_intraday_document_recommended_bundle_coverage.py"
)
RECOMMENDED_BUNDLE_TRACEABILITY_PATH = (
    TEST_ROOT / "test_intraday_document_recommended_bundle_traceability.py"
)
PHASE5_EVIDENCE_TRACEABILITY_PATH = (
    TEST_ROOT / "test_intraday_document_phase5_evidence_traceability.py"
)
SMOKE_MANIFEST_PATH = TEST_ROOT / "test_intraday_document_smoke_manifest_coverage.py"
SMOKE_END_TO_END_PATH = TEST_ROOT / "test_intraday_document_smoke_set_end_to_end.py"

LATE_STAGE_REPRESENTATIVE_PRESETS = {
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m",
}
