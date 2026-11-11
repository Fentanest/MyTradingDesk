"""TradingAgents execution wiring contracts.

V4 conclusion (superseded by AUTH-04): browser mutations no longer carry a
memory-only operator token. The WTS login session cookie authorizes them at the
web gate and RequireOperator; the one-time challenges and confirmations remain.
"""

from pathlib import Path
import re


from .conftest import normalize_source, code_without_comments, parse_entries

ROOT = Path(__file__).resolve().parents[2]






def test_agents_board_keeps_live_write_safety_boundaries():
    source = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "app"
        / "markets"
        / "agents"
        / "page.tsx"
    ).read_text(encoding="utf-8")

    assert 'source !== "live"' in source
    assert "AI 사용량(요금)이 발생합니다" in source
    assert "실전 워치봇에도 꺼진 상태의 작업을 만듭니다" in source
    mutation_state = re.search(r"\buseState\s*<\s*MutationState\s*>\s*\(\s*\{([\s\S]*?)\}\s*\)", code_without_comments(source))
    assert mutation_state is not None
    watch_defaults = re.search(r"\bwatch\s*:\s*\{([^{}]*)\}", mutation_state[1])
    assert watch_defaults is not None
    entries = parse_entries(watch_defaults[1], r'\s*(\w+)\s*:\s*(true|false|"[^"]*"|\d+)\s*(?:,\s*|$)')
    flags = dict(entries)
    assert len(entries) == len(flags), "duplicate watch default"
    assert {"dry": "true", "live": "false"}.items() <= flags.items()
    assert "실전 작업은 꺼진 상태로만 만들어집니다" in source
