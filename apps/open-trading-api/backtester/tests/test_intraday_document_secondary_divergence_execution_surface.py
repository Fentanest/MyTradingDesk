from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOC_PATH = REPO_ROOT / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
CONSTANTS_PATH = REPO_ROOT / "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/constants.ts"
INDICATORS_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/indicators.rs"
DSL_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/dsl.rs"
STRATEGY_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/indicator_map.rs"
RSI_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/rsi_bull_divergence_3m.kis.yaml"
HIGHER_TF_RSI_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/higher_tf_rsi_bull_divergence_atr_trail_3m.kis.yaml"
STOCH_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/stoch_bull_divergence_3m.kis.yaml"
HIGHER_TF_STOCH_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/higher_tf_stoch_bull_divergence_atr_trail_3m.kis.yaml"
MATRIX_PATH = REPO_ROOT / "apps/open-trading-api/backtester/validation/intraday_preset_matrix.json"


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8")
