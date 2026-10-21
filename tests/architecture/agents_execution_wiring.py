"""TradingAgents execution wiring contracts.

V4 conclusion: every browser mutation carries the memory-only operator token.
Matching the old token-less call text was rejected because it would make the
architecture gate fail precisely when the authorization boundary is present.
"""

from pathlib import Path
import re


from .conftest import normalize_source, code_without_comments, parse_entries
from .ui_components_contracts import extract_ts_functions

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
    auth = (frontend / "app" / "markets" / "agents" / "OperatorAuthDialog.tsx").read_text(encoding="utf-8")

    assert normalize_source('getTradingAgentsMeta()', language="ts") in normalize_source(page, language="ts")
    assert "meta.providers.map" in page
    assert normalize_source('createTradingAgentsRun(payload, token)', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('cancelTradingAgentsRun(selected.run_id, operatorToken.trim())', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('requeueTradingAgentsRun(selected.run_id, operatorToken.trim())', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('createTradingAgentsWatchJob(selected.run_id', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('}, operatorToken.trim())', language="ts") in normalize_source(page, language="ts")
    # P8 UI-067: the same memory-only input now lives in the admin dialog.
    assert normalize_source('import { OperatorAuthDialog } from "./OperatorAuthDialog"', language="ts") in normalize_source(page, language="ts")
    assert any(
        element["tag"] == "OperatorAuthDialog" and not element["spreads"]
        and all(element["attributes"].get(name) == {"kind": "expression", "text": value}
                for name, value in {"open": "authDialogOpen", "token": "operatorToken",
                                    "onTokenChange": "setOperatorToken"}.items())
        for element in extract_ts_functions(page, jsx=True)
    )
    assert normalize_source('const [operatorToken, setOperatorToken] = useState("")', language="ts") in normalize_source(page, language="ts")
    assert 'type="password"' in auth
    assert 'autoComplete="off"' in auth
    assert any(
        element["tag"] == "input" and not element["spreads"]
        and element["attributes"].get("value") == {"kind": "expression", "text": "token"}
        and element["attributes"].get("onChange", {}).get("kind") == "expression"
        and normalize_source(element["attributes"].get("onChange", {}).get("text", ""), language="ts")
            == normalize_source("(event) => onTokenChange(event.target.value)", language="ts")
        for element in extract_ts_functions(auth, jsx=True)
    )
    for source in (page, auth):
        assert "localStorage" not in source
        assert "sessionStorage" not in source
    # SW-P21-F4: the only browser-storage user is the pending-submit record; it keeps request input, never the operator token.
    pending = (frontend / "app" / "markets" / "agents" / "pending-submit.ts").read_text(encoding="utf-8")
    pending_code = code_without_comments(pending)
    assert "localStorage" not in pending_code
    for secret_marker in ("token", "Token", "Authorization", "operator"):
        assert secret_marker not in pending_code
    assert normalize_source("pendingSubmits.pendingFor(payload, display)", language="ts") in normalize_source(page, language="ts")
    assert normalize_source('!operatorToken.trim()', language="ts") in normalize_source(page, language="ts")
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
