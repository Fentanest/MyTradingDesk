import json
from collections import Counter
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[4]
MATRIX_PATH = REPO_ROOT / "apps/open-trading-api/backtester/validation/intraday_preset_matrix.json"




def test_experimental_validation_case_ids_are_unique_per_surface() -> None:
    matrix = json.loads(MATRIX_PATH.read_text(encoding="utf-8"))
    duplicates: list[str] = []
    for section in ("backtest_smoke_cases", "watchbot_invariant_cases"):
        ids = [str(case["strategy_id"]) for case in matrix.get(section, [])]
        counts = Counter(ids)
        duplicates.extend(
            f"{section}:{template_id}"
            for template_id, count in counts.items()
            if count > 1
        )

    assert not duplicates, f"duplicate validation surface ids: {sorted(duplicates)}"
