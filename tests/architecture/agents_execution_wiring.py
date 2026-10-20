"""TradingAgents execution wiring contracts.

V4 conclusion: every browser mutation carries the memory-only operator token.
Matching the old token-less call text was rejected because it would make the
architecture gate fail precisely when the authorization boundary is present.
"""

from pathlib import Path
import re


from .conftest import normalize_source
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

    assert normalize_source('getTradingAgentsMeta()') in normalize_source(page)
    assert "meta.providers.map" in page
    assert normalize_source('createTradingAgentsRun(payload, token)') in normalize_source(page)
    assert normalize_source('cancelTradingAgentsRun(selected.run_id, operatorToken.trim())') in normalize_source(page)
    assert normalize_source('requeueTradingAgentsRun(selected.run_id, operatorToken.trim())') in normalize_source(page)
    assert normalize_source('createTradingAgentsWatchJob(selected.run_id') in normalize_source(page)
    assert normalize_source('}, operatorToken.trim())') in normalize_source(page)
    # P8 UI-067: the same memory-only input now lives in the admin dialog.
    assert normalize_source('import { OperatorAuthDialog } from "./OperatorAuthDialog"') in normalize_source(page)
    assert any(
        element["tag"] == "OperatorAuthDialog" and not element["spreads"]
        and all(element["attributes"].get(name) == {"kind": "expression", "text": value}
                for name, value in {"open": "authDialogOpen", "token": "operatorToken",
                                    "onTokenChange": "setOperatorToken"}.items())
        for element in extract_ts_functions(page, jsx=True)
    )
    assert normalize_source('const [operatorToken, setOperatorToken] = useState("")') in normalize_source(page)
    assert 'type="password"' in auth
    assert 'autoComplete="off"' in auth
    assert any(
        element["tag"] == "input" and not element["spreads"]
        and element["attributes"].get("value") == {"kind": "expression", "text": "token"}
        and element["attributes"].get("onChange", {}).get("kind") == "expression"
        and normalize_source(element["attributes"].get("onChange", {}).get("text", ""))
            == normalize_source("(event) => onTokenChange(event.target.value)")
        for element in extract_ts_functions(auth, jsx=True)
    )
    for source in (page, auth):
        assert "localStorage" not in source
        assert "sessionStorage" not in source
    assert normalize_source('!operatorToken.trim()') in normalize_source(page)
    assert "tradingAgentsSectionReportDocxPath" in page
    assert "tradingAgentsAgentReportDocxPath" in page
    assert "FORM_PROVIDERS" not in mocks
    assert "FORM_ANALYSTS" not in mocks
    assert normalize_source('apiGet<TradingAgentsMetaResponse>("/api/trading-agents/meta")') in normalize_source(api)
    assert normalize_source('getTradingAgentsRun(effectiveSelectedId)') in normalize_source(page)
    assert normalize_source('TradingAgentsRunSummary[]') in normalize_source(api)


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
    assert "LLM 사용량이 발생합니다" in source
    assert "실주문 워크스페이스에도 비활성 잡을 생성합니다" in source
    mutation_state = re.search(r"\buseState\s*<\s*MutationState\s*>\s*\(\s*\{([\s\S]*?)\}\s*\)", source)
    assert mutation_state is not None
    watch_defaults = re.search(r"\bwatch\s*:\s*\{([^{}]*)\}", mutation_state[1])
    assert watch_defaults is not None
    flags = dict(re.findall(r"\b(dry|live)\s*:\s*(true|false)\b", watch_defaults[1]))
    assert flags == {"dry": "true", "live": "false"}
    assert "실주문 잡은 비활성 상태로만 생성된다" in source
