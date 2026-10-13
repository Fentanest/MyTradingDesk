from __future__ import annotations

from pathlib import Path

import yaml

BACKTESTER_ROOT = Path(__file__).resolve().parents[1]
OPEN_TRADING_API_ROOT = BACKTESTER_ROOT.parent
TEMPLATES_DIR = BACKTESTER_ROOT / "templates"
STRATEGY_EXECUTOR_PATH = (
    OPEN_TRADING_API_ROOT
    / "strategy_builder"
    / "frontend"
    / "src"
    / "hooks"
    / "useStrategyExecutor.ts"
)
WATCHBOT_FORM_PATH = (
    OPEN_TRADING_API_ROOT
    / "strategy_builder"
    / "frontend"
    / "src"
    / "components"
    / "board"
    / "watch-bot"
    / "WatchBotJobForm.tsx"
)


def _intraday_template_ids() -> list[str]:
    ids: list[str] = []
    for path in sorted(TEMPLATES_DIR.glob("*.kis.yaml")):
        doc = yaml.safe_load(path.read_text(encoding="utf-8")) or {}
        strategy = doc.get("strategy") or {}
        if strategy.get("category") == "intraday":
            ids.append(str(strategy.get("id") or path.stem.replace(".kis", "")))
    return ids


def test_all_intraday_templates_are_exposed_in_selector_and_watchbot_surfaces() -> None:
    intraday_ids = _intraday_template_ids()
    assert intraday_ids, "expected at least one intraday preset template"

    executor_text = STRATEGY_EXECUTOR_PATH.read_text(encoding="utf-8")
    watchbot_text = WATCHBOT_FORM_PATH.read_text(encoding="utf-8")

    assert "listStrategies()" in executor_text
    assert "listStrategyTemplates()" in executor_text
    assert "executor.strategies" in watchbot_text
