from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOC_PATH = REPO_ROOT / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/volume_spike_reclaim_3m.kis.yaml"
HIGHER_TF_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/higher_tf_volume_spike_reclaim_3m.kis.yaml"
MATRIX_PATH = REPO_ROOT / "apps/open-trading-api/backtester/validation/intraday_preset_matrix.json"


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8")
