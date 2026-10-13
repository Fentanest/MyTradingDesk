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






def test_late_stage_representative_presets_stay_linked_across_smoke_phase5_and_recommendations() -> None:
    bundle_coverage_text = RECOMMENDED_BUNDLE_COVERAGE_PATH.read_text(encoding="utf-8")
    bundle_traceability_text = RECOMMENDED_BUNDLE_TRACEABILITY_PATH.read_text(encoding="utf-8")
    phase5_traceability_text = PHASE5_EVIDENCE_TRACEABILITY_PATH.read_text(encoding="utf-8")
    smoke_manifest_text = SMOKE_MANIFEST_PATH.read_text(encoding="utf-8")
    smoke_end_to_end_text = SMOKE_END_TO_END_PATH.read_text(encoding="utf-8")

    for preset in LATE_STAGE_REPRESENTATIVE_PRESETS:
        assert preset in bundle_coverage_text, (
            f"recommended bundle coverage no longer references {preset}"
        )
        assert preset in bundle_traceability_text, (
            f"recommended bundle traceability no longer references {preset}"
        )
        assert preset in phase5_traceability_text, (
            f"phase5 evidence traceability no longer references {preset}"
        )
        assert preset in smoke_manifest_text, (
            f"smoke manifest coverage no longer references {preset}"
        )
        assert preset in smoke_end_to_end_text, (
            f"smoke end-to-end coverage no longer references {preset}"
        )

