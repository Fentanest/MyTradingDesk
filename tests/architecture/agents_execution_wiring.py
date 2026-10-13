"""TradingAgents execution wiring contracts.

V4 conclusion: every browser mutation carries the memory-only operator token.
Matching the old token-less call text was rejected because it would make the
architecture gate fail precisely when the authorization boundary is present.
"""

from pathlib import Path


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

    assert "getTradingAgentsMeta()" in page
    assert "meta.providers.map" in page
    assert "createTradingAgentsRun(payload, token)" in page
    assert "cancelTradingAgentsRun(selected.run_id, operatorToken.trim())" in page
    assert "requeueTradingAgentsRun(selected.run_id, operatorToken.trim())" in page
    assert "createTradingAgentsWatchJob(selected.run_id" in page
    assert "}, operatorToken.trim())" in page
    # P8 UI-067: the same memory-only input now lives in the admin dialog.
    assert 'import { OperatorAuthDialog } from "./OperatorAuthDialog"' in page
    assert '<OperatorAuthDialog open={authDialogOpen} token={operatorToken} onTokenChange={setOperatorToken}' in page
    assert 'const [operatorToken, setOperatorToken] = useState("")' in page
    assert 'type="password"' in auth
    assert 'autoComplete="off"' in auth
    assert 'value={token} onChange={(event) => onTokenChange(event.target.value)}' in auth
    for source in (page, auth):
        assert "localStorage" not in source
        assert "sessionStorage" not in source
    assert "!operatorToken.trim()" in page
    assert "tradingAgentsSectionReportDocxPath" in page
    assert "tradingAgentsAgentReportDocxPath" in page
    assert "FORM_PROVIDERS" not in mocks
    assert "FORM_ANALYSTS" not in mocks
    assert 'apiGet<TradingAgentsMetaResponse>("/api/trading-agents/meta")' in api
    assert "getTradingAgentsRun(effectiveSelectedId)" in page
    assert "TradingAgentsRunSummary[]" in api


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
    assert 'watch: { dry: true, live: false' in source
    assert "실주문 잡은 비활성 상태로만 생성된다" in source
