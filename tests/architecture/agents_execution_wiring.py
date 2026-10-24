"""TradingAgents execution wiring contracts.

V4 conclusion (superseded by AUTH-04): browser mutations no longer carry a
memory-only operator token. The WTS login session cookie authorizes them at the
web gate and RequireOperator; the one-time challenges and confirmations remain.
"""

from pathlib import Path
import re


from .conftest import normalize_source, code_without_comments, parse_entries

ROOT = Path(__file__).resolve().parents[2]


def test_tradingagents_gateway_exposes_execution_and_artifact_contracts():
    source = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "handlers"
        / "trading_agents.go"
    ).read_text(encoding="utf-8")

    for route in (
        'g.Get("/meta"',
        'g.Post("/runs/:runId/cancel"',
        'g.Post("/runs/:runId/requeue"',
        'g.Post("/runs/:runId/watch-job"',
        'g.Get("/reports/:runId/sections/:sectionKey/docx"',
        'g.Get("/reports/:runId/agents/:agentKey/docx"',
    ):
        assert route in source


def test_agents_board_uses_live_meta_and_all_execution_mutations():
    frontend = ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend" / "src"
    page = (frontend / "app" / "markets" / "agents" / "page.tsx").read_text(encoding="utf-8")
    mocks = (frontend / "app" / "markets" / "agents" / "mocks.ts").read_text(encoding="utf-8")
    api = (frontend / "lib" / "api" / "trading-agents.ts").read_text(encoding="utf-8")

    assert normalize_source('getTradingAgentsMeta()', language="ts") in normalize_source(page, language="ts")
    assert "meta.providers.map" in page
    assert normalize_source('createTradingAgentsRun(payload)', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('cancelTradingAgentsRun(selected.run_id)', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('requeueTradingAgentsRun(selected.run_id)', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('createTradingAgentsWatchJob(selected.run_id, { ...request, client_request_id: pending.id })', language="ts") in normalize_source(page, language="ts")
    # AUTH-04: writes are authorized by the WTS login session cookie. The former
    # memory-only token dialog and every bearer argument are gone; confirmations stay.
    assert not (frontend / "app" / "markets" / "agents" / "OperatorAuthDialog.tsx").exists()
    for marker in ("operatorToken", "OperatorAuthDialog", 'type="password"'):
        assert marker not in page
    for marker in ("Authorization", "Bearer", "operatorToken"):
        assert marker not in api
    assert "localStorage" not in page
    assert "sessionStorage" not in page
    # SW-P21-F4: the only browser-storage user is the pending-submit record; it keeps request input, never the operator token.
    pending = (frontend / "app" / "markets" / "agents" / "pending-submit.ts").read_text(encoding="utf-8")
    pending_code = code_without_comments(pending)
    assert "localStorage" not in pending_code
    for secret_marker in ("token", "Token", "Authorization", "operator"):
        assert secret_marker not in pending_code
    assert normalize_source("pendingSubmits.newPending(payload, display)", language="ts") in normalize_source(page, language="ts")
    assert "tradingAgentsSectionReportDocxPath" in page
    assert "tradingAgentsAgentReportDocxPath" in page
    assert "FORM_PROVIDERS" not in mocks
    assert "FORM_ANALYSTS" not in mocks
    assert normalize_source('apiGet<TradingAgentsMetaResponse>("/api/trading-agents/meta")', language="ts") in normalize_source(api, language="ts")
    assert normalize_source('getTradingAgentsRun(effectiveSelectedId)', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('TradingAgentsRunSummary[]', language="ts") in normalize_source(api, language="ts")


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
