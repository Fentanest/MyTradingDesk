"""Track F global navigation registry, rail, and shell integration contracts.

The source registry is the page-listing authority and the two generated mirrors
must remain byte-identical. A fixed overlay and data-hook subscription were
rejected because they would overlap mobile order controls and join the desk's
high-frequency render path. N13 stage3 keeps portfolio page reads tokenless
and automatic; manual capture authentication remains an API-only boundary.
Requiring its removed confirmation/token controls on the page is rejected.
"""

from pathlib import Path
import re


from .conftest import normalize_source, code_without_comments, parse_entries

ROOT = Path(__file__).resolve().parents[2]
OPEN_API = ROOT / "apps" / "open-trading-api"
SHARED = OPEN_API / "frontend-shared" / "src"
WORKSPACE = OPEN_API / "strategy_builder" / "frontend" / "src"


EXPECTED_PAGES = {
    "market-kr": "/trading/markets",
    "market-us": "/trading/markets/overseas-stock",
    "market-indices": "/trading/markets/indices",
    "market-investors": "/trading/markets/investor-aggregates",
    "market-watchlist": "/trading/markets/watchlist",
    "system-status": "/trading/system/status",
    "portfolio": "/trading/portfolio",
    "settings": "/trading/settings",
    "builder": "/trading/builder",
    "agents": "/trading/markets/agents",
    "watch-dry": "/trading/watch-bot",
    "watch-live": "/watch-live/watch-bot",
}


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8")












def test_system_status_is_admitted_and_operator_writes_use_the_login_session():
    """Authentication lint: browser writes cannot acquire a bearer or persist credentials."""
    panel = _read(WORKSPACE / "components/system/SystemStatusPanel.tsx")
    client = _read(WORKSPACE / "lib/api/system-status.ts")
    assert 'type="password"' not in panel
    assert "Bearer" not in client and "Authorization" not in client
    for source in (panel, client):
        for storage in ("localStorage", "sessionStorage"):
            assert f"{storage}.setItem" not in source
            assert f"{storage}.getItem" not in source


def test_portfolio_is_admitted_and_automatic_page_reads_stay_tokenless():
    """Authentication lint: capture stays challenge-bound and credentials stay out of storage."""
    panel = _read(WORKSPACE / "components/portfolio/PortfolioPanel.tsx")
    client = _read(WORKSPACE / "lib/api/portfolio.ts")
    assert "operatorOptions" not in client and "Bearer" not in client
    capture_body = re.search(r'"/api/portfolio/snapshots/capture"\s*,\s*\{([^{}]*)\}', code_without_comments(client))
    assert capture_body is not None
    fields = dict(parse_entries(capture_body[1], r"\s*(\w+)\s*:\s*([^,{}]+?)\s*(?:,\s*|$)"))
    assert fields == {"idempotency_key": "idempotencyKey", "challenge_id": "challengeID"}
    for source in (panel, client):
        for storage in ("localStorage", "sessionStorage"):
            assert f"{storage}.setItem" not in source
            assert f"{storage}.getItem" not in source
