from pathlib import Path
import json


REPO_ROOT = Path(__file__).resolve().parents[4]
TEMPLATES_DIR = Path(__file__).resolve().parents[1] / "templates_experimental"
MATRIX_PATH = Path(__file__).resolve().parents[1] / "validation" / "intraday_preset_matrix.json"


DOCUMENT_RECOMMENDED_PRESETS = {
    "3m_bb_volume_breakout": "bb_volume_breakout_3m",
    "3m_opening_range_reclaim": "opening_range_reclaim_3m",
    "15m_ma20_stoch_pullback": "ma20_stoch_pullback_15m",
    "15m_orb_supercycle_trail": "orb_supercycle_trail_15m",
}
