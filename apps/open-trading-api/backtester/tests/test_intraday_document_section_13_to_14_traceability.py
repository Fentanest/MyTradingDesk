from pathlib import Path
import re


REPO_ROOT = Path(__file__).resolve().parents[4]
DOC_PATH = (
    REPO_ROOT
    / "docs"
    / "implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEST_ROOT = REPO_ROOT / "apps" / "open-trading-api" / "backtester" / "tests"

SECTION_MARKERS = ["13.1", "13.2", "13.3", "13.4", "14"]
DOC_PROOF_ANCHORS = [
    "test_intraday_document_risk_judgment_alignment.py",
    "test_intraday_document_representative_branch_coverage.py",
    "test_intraday_document_recommended_bundle_traceability.py",
    "test_intraday_document_representative_root_to_higher_tf_mapping.py",
    "test_intraday_document_higher_tf_anchor_traceability.py",
    "test_intraday_document_recommended_bundle_to_higher_tf_traceability.py",
]
DOC_REPRESENTATIVE_TOKENS = [
    "macd_bull_divergence_3m",
    "rsi_bull_divergence_3m",
    "stoch_bull_divergence_3m",
    "bb_volume_psar_supercycle_3m",
    "ma20_stoch_psar_supercycle_15m",
    "bb_volume_breakout_3m",
    "opening_range_reclaim_3m",
    "ma20_stoch_pullback_15m",
    "orb_supercycle_trail_15m",
    "higher_tf_bb_volume_breakout_3m",
    "higher_tf_orb_reclaim_3m",
    "higher_tf_macd_bull_divergence_3m",
    "higher_tf_vwap_compression_breakout_15m",
    "higher_tf_ma20_stoch_pullback_15m",
    "higher_tf_orb_supercycle_trail_15m",
]
SUPPORTING_GUARD_EXPECTATIONS = {
    "test_intraday_document_risk_judgment_alignment.py": [
        "macd_bull_divergence_3m",
        "rsi_bull_divergence_3m",
        "stoch_bull_divergence_3m",
        "bb_volume_psar_supercycle_3m",
        "ma20_stoch_psar_supercycle_15m",
    ],
    "test_intraday_document_representative_branch_coverage.py": [
        "bb_volume_breakout_3m",
        "opening_range_reclaim_3m",
        "ma20_stoch_pullback_15m",
        "orb_supercycle_trail_15m",
    ],
    "test_intraday_document_recommended_bundle_traceability.py": [
        "bb_volume_breakout_3m",
        "opening_range_reclaim_3m",
        "ma20_stoch_pullback_15m",
        "orb_supercycle_trail_15m",
    ],
    "test_intraday_document_representative_root_to_higher_tf_mapping.py": [
        "bb_volume_breakout_3m",
        "opening_range_reclaim_3m",
        "ma20_stoch_pullback_15m",
        "orb_supercycle_trail_15m",
        "higher_tf_bb_volume_breakout_3m",
        "higher_tf_orb_reclaim_3m",
        "higher_tf_ma20_stoch_pullback_15m",
        "higher_tf_orb_supercycle_trail_15m",
    ],
    "test_intraday_document_higher_tf_anchor_traceability.py": [
        "higher_tf_bb_volume_breakout_3m",
        "higher_tf_orb_reclaim_3m",
        "higher_tf_macd_bull_divergence_3m",
        "higher_tf_vwap_compression_breakout_15m",
        "higher_tf_ma20_stoch_pullback_15m",
        "higher_tf_orb_supercycle_trail_15m",
    ],
    "test_intraday_document_recommended_bundle_to_higher_tf_traceability.py": [
        "bb_volume_breakout_3m",
        "opening_range_reclaim_3m",
        "ma20_stoch_pullback_15m",
        "orb_supercycle_trail_15m",
        "higher_tf_bb_volume_breakout_3m",
        "higher_tf_orb_reclaim_3m",
        "higher_tf_ma20_stoch_pullback_15m",
        "higher_tf_orb_supercycle_trail_15m",
    ],
}
