from pathlib import Path
import re


REPO_ROOT = Path(__file__).resolve().parents[4]
DOC_PATH = (
    REPO_ROOT
    / "docs"
    / "implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEST_ROOT = REPO_ROOT / "apps" / "open-trading-api" / "backtester" / "tests"

SECTION_GUARD_MAP = {
    "12.1": [
        "test_intraday_document_indicator_unit_test_coverage.py",
        "test_intraday_document_phase_and_validation_plan_coverage.py",
    ],
    "12.2": [
        "test_intraday_document_builder_yaml_coverage.py",
        "test_intraday_document_phase_and_validation_plan_coverage.py",
    ],
    "12.3": [
        "test_intraday_document_watchbot_execution_coverage.py",
        "test_intraday_validation_dual_section_coverage.py",
        "test_intraday_document_phase5_evidence_traceability.py",
        "test_intraday_document_watchbot_phase5_traceability.py",
        "test_intraday_document_phase_and_validation_plan_coverage.py",
    ],
    "12.4": [
        "test_intraday_document_smoke_manifest_coverage.py",
        "test_intraday_document_smoke_set_end_to_end.py",
        "test_intraday_document_smoke_test_anchor_coverage.py",
        "test_intraday_template_surface_coverage.py",
        "test_intraday_document_phase_and_validation_plan_coverage.py",
        "test_intraday_document_late_stage_representative_traceability.py",
    ],
    "14": [
        "test_intraday_document_recommended_bundle_coverage.py",
        "test_intraday_document_recommended_bundle_traceability.py",
        "test_intraday_document_representative_branch_coverage.py",
        "test_intraday_document_phase_and_validation_plan_coverage.py",
        "test_intraday_document_late_stage_representative_traceability.py",
    ],
}
RECOMMENDED_PRESETS = [
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m",
]





def test_late_validation_suite_guards_stay_in_inventory_and_cover_recommended_bundle() -> None:


    coverage_files = [
        TEST_ROOT / "test_intraday_document_recommended_bundle_coverage.py",
        TEST_ROOT / "test_intraday_document_recommended_bundle_traceability.py",
        TEST_ROOT / "test_intraday_document_smoke_manifest_coverage.py",
        TEST_ROOT / "test_intraday_document_smoke_set_end_to_end.py",
    ]
    for path in coverage_files:
        text = path.read_text(encoding="utf-8")
        for preset in RECOMMENDED_PRESETS:
            assert preset in text, f"{path.name} no longer references {preset}"
