"""C6 wiring boundary for the metered Alpha Vantage transport.

Conclusion: one Python transport owns the external URL and ledger; the React
board can read its five-field status only through the Gateway. P4d also makes
the transport's seven non-price functions an exact admission set and overwrites
the outbound function parameter from that checked value. Exact static paths are
intentional. Auto-derived allowlists and caller-controlled function mismatches
were rejected because either would approve a price bypass.
"""

from pathlib import Path

from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]
DATAFLOWS = ROOT / "apps/tradingagents/tradingagents/dataflows"


def test_alpha_http_send_and_ledger_have_one_owner() -> None:
    executable = {
        path.relative_to(ROOT): path.read_text(encoding="utf-8")
        for path in DATAFLOWS.glob("*.py")
    }
    url_owners = {
        path for path, source in executable.items() if "www.alphavantage.co/query" in source
    }
    assert url_owners == {
        Path(
            "apps/tradingagents/tradingagents/dataflows/alpha_vantage_transport.py"
        )
    }

    transport = executable[
        Path("apps/tradingagents/tradingagents/dataflows/alpha_vantage_transport.py")
    ]
    common = executable[
        Path("apps/tradingagents/tradingagents/dataflows/alpha_vantage_common.py")
    ]
    advanced = executable[
        Path("apps/tradingagents/tradingagents/dataflows/advanced_market_data.py")
    ]
    transcript = advanced.split("def get_earnings_call_transcript", 1)[1].split(
        "def get_official_filing_body", 1
    )[0]

    assert "requests.get" in transport
    assert "fcntl.flock" in transport
    assert "ZoneInfo(\"America/New_York\")" in transport
    assert normalize_source('ALLOWED_NON_PRICE_FUNCTIONS = frozenset(', language="python") in normalize_source(transport, language="python")
    for function_name in (
        "BALANCE_SHEET",
        "CASH_FLOW",
        "EARNINGS_CALL_TRANSCRIPT",
        "INCOME_STATEMENT",
        "INSIDER_TRANSACTIONS",
        "NEWS_SENTIMENT",
        "OVERVIEW",
    ):
        assert f'"{function_name}"' in transport
    assert normalize_source('request_params["function"] = normalized_function', language="python") in normalize_source(transport, language="python")
    assert normalize_source('record_alpha_vantage_send(normalized_function', language="python") in normalize_source(transport, language="python")
    assert '"TIME_SERIES_DAILY"' not in transport
    assert "requests.get" not in common
    assert "send_alpha_vantage_request" in common
    assert "requests.get" not in transcript
    assert "send_alpha_vantage_request" in transcript


def test_quota_endpoint_gateway_typed_client_and_corner_badge_are_wired() -> None:
    app = (
        ROOT / "apps/tradingagents/tradingagents/web/app.py"
    ).read_text(encoding="utf-8")
    gateway = (
        ROOT
        / "apps/open-trading-api/api-gateway-go/handlers/trading_agents.go"
    ).read_text(encoding="utf-8")
    client = (
        ROOT
        / "apps/open-trading-api/strategy_builder/frontend/src/lib/api/trading-agents.ts"
    ).read_text(encoding="utf-8")
    board = (
        ROOT
        / "apps/open-trading-api/strategy_builder/frontend/src/app/markets/agents/page.tsx"
    ).read_text(encoding="utf-8")

    assert normalize_source('@app.get("/api/alpha-vantage/quota")', language="python") in normalize_source(app, language="python")
    assert 'g.Get("/alpha-vantage/quota"' in gateway
    assert '"/api/alpha-vantage/quota"' in gateway
    assert '"/api/trading-agents/alpha-vantage/quota"' in client
    assert 'authoritative: false' in client
    assert 'data-testid="alpha-vantage-quota"' in board
    assert "ALPHA_QUOTA_TOOLTIP" in board
    for disclosure in (
        "공식 리셋 시각은 공개되지 않았습니다",
        "롤링 24시간은 커뮤니티 통설",
        "외부 사용은 관측할 수 없습니다",
    ):
        assert disclosure in client
