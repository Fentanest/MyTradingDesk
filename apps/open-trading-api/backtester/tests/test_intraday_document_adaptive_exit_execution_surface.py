from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOC_PATH = REPO_ROOT / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
CONSTANTS_PATH = REPO_ROOT / "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/constants.ts"
INDICATORS_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/indicators.rs"
DSL_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/dsl.rs"
STRATEGY_PATH = REPO_ROOT / "apps/open-trading-api/core-engine-rust/src/indicator_map.rs"
HIGHER_TF_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/higher_tf_adaptive_exit_regime_15m.kis.yaml"
VWAP_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/vwap_adaptive_exit_regime_15m.kis.yaml"
WATCHBOT_EXEC_TEST_PATH = REPO_ROOT / "apps/open-trading-api/backtester/tests/test_intraday_document_watchbot_execution_coverage.py"
MATRIX_PATH = REPO_ROOT / "apps/open-trading-api/backtester/validation/intraday_preset_matrix.json"


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8")
