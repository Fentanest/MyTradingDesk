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


def test_global_navigation_registry_lists_every_top_level_page_once():
    source = _read(SHARED / "nav" / "services.ts")
    navigation = source[
        source.index("export const GLOBAL_NAVIGATION: GlobalNavigationEntry[]") :
        source.index("export const GLOBAL_NAVIGATION_BY_ID")
    ]

    assert normalize_source('export const GLOBAL_NAVIGATION', language="ts") in normalize_source(source, language="ts")
    assert "currentGlobalNavigationId" in source
    for page_id, public_path in EXPECTED_PAGES.items():
        assert navigation.count(f'id: "{page_id}"') == 1
        assert navigation.count(f'path: "{public_path}"') == 1
    for removed in ("market-nps", "market-candle-store"):
        assert f'id: "{removed}"' not in source
    for removed in ("/markets/nps", "/markets/candle-store"):
        assert f'"{removed}"' not in _read(WORKSPACE / "lib" / "app-flavor.ts")
    assert navigation.count('id: "backtest"') == 1
    assert not re.search(r"\d+\.\d+\.\d+\.\d+", navigation)
    assert "NEXT_PUBLIC_BACKTEST_URL" in source and ":8081/backtest/" in source
    assert "get path() {\n      return backtestUrl();" in navigation
    gateway = ROOT / "apps" / "web-gateway"
    assert "location /backtest" not in _read(gateway / "nginx.conf")
    assert "backtester-ui" not in _read(gateway / "nginx.conf")
    assert 'path: "/backtest"' not in _read(gateway / "html" / "index.html")


def test_global_rail_is_static_and_has_no_market_or_session_data_dependency():
    source = _read(SHARED / "nav" / "GlobalNavRail.tsx")

    assert "memo(function GlobalNavRail" in source
    assert "GLOBAL_NAVIGATION.map" in source
    assert 'data-testid="global-nav-rail"' in source
    assert 'data-testid="global-nav-content"' in source
    scroll = re.search(r"\bnode\s*\.\s*scrollIntoView\s*\(\s*\{([^{}]*)\}", code_without_comments(source))
    assert scroll is not None
    entries = parse_entries(scroll[1], r"\s*(\w+)\s*:\s*([^,{}]+?)\s*(?:,\s*|$)")
    options = dict(entries)
    assert len(entries) == len(options), "duplicate scroll option"
    assert options == {"block": '"nearest"', "inline": '"center"'}
    assert normalize_source('if (onNavigate) onNavigate(navigate)', language="ts") in normalize_source(source, language="ts")
    for forbidden in (
        "useState",
        "useEffect",
        "useDesk",
        "/api/",
        "session-cache",
        "EventSource",
        "WebSocket",
    ):
        assert forbidden not in source


def test_global_rail_source_is_synced_to_workspace():
    source = _read(SHARED / "nav" / "GlobalNavRail.tsx")
    for frontend in (WORKSPACE,):
        generated = _read(
            frontend / "generated" / "frontend-shared" / "nav" / "GlobalNavRail.tsx"
        )
        assert generated == source
        assert _read(frontend / "generated" / "frontend-shared" / "nav" / "services.ts") == _read(SHARED / "nav" / "services.ts")


def test_every_formal_shell_mounts_the_shared_global_navigation_frame():
    shell_paths = (
        WORKSPACE / "components" / "markets" / "shared" / "desk" / "DeskLayout.tsx",
        WORKSPACE
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "mobile"
        / "DeskMobileShell.tsx",
        WORKSPACE / "components" / "board" / "BoardShell.tsx",
    )
    for path in shell_paths:
        source = _read(path)
        assert "GlobalNavFrame" in source, path
        assert "@/generated/frontend-shared/nav/GlobalNavRail" in source, path


def test_formal_board_shell_has_no_duplicate_local_navigation():
    board_shell = _read(WORKSPACE / "components" / "board" / "BoardShell.tsx")
    assert "BOARD_MENU_GROUPS" not in board_shell
    assert "MobileWorkspaceNav" not in board_shell
    assert not (WORKSPACE / "components" / "board" / "MobileWorkspaceNav.tsx").exists()


def test_system_status_is_admitted_and_operator_writes_use_the_login_session():
    flavor = _read(WORKSPACE / "lib" / "app-flavor.ts")
    registry = _read(SHARED / "nav" / "services.ts")
    panel = _read(WORKSPACE / "components" / "system" / "SystemStatusPanel.tsx")
    client = _read(WORKSPACE / "lib" / "api" / "system-status.ts")

    assert '"/system/status"' in flavor
    assert 'appPath: "/system/status"' in registry
    assert normalize_source('<BoardShell', language="ts") in normalize_source(panel, language="ts")
    assert 'active="/system/status"' in panel
    assert "15_000" in panel
    assert normalize_source('document.visibilityState === "visible"', language="ts") in normalize_source(panel, language="ts")
    # AUTH-04: no operator token input or bearer; the login session authorizes writes.
    assert 'type="password"' not in panel
    assert "Bearer" not in client and "Authorization" not in client
    assert "실계좌 안전 경계 — 수동 검증 제외" in panel
    assert "키움 실계좌에는 자동·수동 연결 확인을 실행하지 않습니다." in panel
    assert "캔들 백필 제어" not in panel
    assert "mutateCandleIngestion" not in client
    assert "validateCredentialNow" in panel
    assert "issueOperatorChallenge" in panel
    for source in (panel, client):
        assert "localStorage.setItem" not in source
        assert "sessionStorage.setItem" not in source
        assert "localStorage.getItem" not in source
        assert "sessionStorage.getItem" not in source


def test_portfolio_is_admitted_and_automatic_page_reads_stay_tokenless():
    flavor = _read(WORKSPACE / "lib" / "app-flavor.ts")
    registry = _read(SHARED / "nav" / "services.ts")
    panel = _read(WORKSPACE / "components" / "portfolio" / "PortfolioPanel.tsx")
    quote_hook = _read(
        WORKSPACE
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "useQuoteOnlyStream.ts"
    )
    desk_hook = _read(
        WORKSPACE
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "useDeskLiveData.ts"
    )
    client = _read(WORKSPACE / "lib" / "api" / "portfolio.ts")

    assert '"/portfolio"' in flavor
    assert 'appPath: "/portfolio"' in registry
    assert normalize_source('<BoardShell', language="ts") in normalize_source(panel, language="ts")
    assert 'active="/portfolio"' in panel
    # N13 U1 removes manual controls/imports/state from this page, not the
    # authenticated capture API used by operators outside the page.
    for forbidden in (
        "window.confirm", 'type="password"', "capturePortfolioSnapshots",
        "requestOperatorChallenge", "portfolio_snapshot_capture",
        "operatorOptions", "setToken", "setChallenge", "challengeID",
    ):
        assert forbidden not in panel
    assert normalize_source('getPortfolioPublicPerformance(controller.signal)', language="ts") in normalize_source(panel, language="ts")
    assert normalize_source('const cached = await getPortfolioSnapshots(controller.signal)', language="ts") in normalize_source(panel, language="ts")
    assert normalize_source('const fresh = await getPortfolioOverview(controller.signal)', language="ts") in normalize_source(panel, language="ts")
    assert panel.index("getPortfolioSnapshots(controller.signal)") < panel.index(
        "getPortfolioOverview(controller.signal)"
    )
    for path in ("snapshots", "overview", "performance"):
        assert f'"/api/portfolio/{path}"' in client
    assert normalize_source('apiGet<ApiResponse<unknown>>("/api/portfolio/snapshots", { signal })', language="ts") in normalize_source(client, language="ts")
    assert normalize_source('apiGet<ApiResponse<unknown>>("/api/portfolio/overview", { signal })', language="ts") in normalize_source(client, language="ts")
    assert normalize_source('apiGet<ApiResponse<unknown>>("/api/portfolio/performance", { signal })', language="ts") in normalize_source(client, language="ts")
    # SW-P5 (D30): no blanket "2일치" text; each performance state is shown as itself.
    assert "2일치" not in panel and "스냅샷" not in panel
    # D2 wording; signal-only automatic GETs above still enforce the boundary.
    assert "전 계좌 자동 조회" in panel
    assert "전체 계좌 잔고·수익률" in panel
    assert "전 계좌 조회 (실계좌 fan-out)" not in panel
    # Exact automatic GETs above remain signal-only and decode the raw DTO.
    assert client.count("decodePortfolioPage(requireData(await apiGet<ApiResponse<unknown>>") == 3
    assert normalize_source('apiGet<PortfolioPublicPerformance>("/api/portfolio/public-performance", { signal })', language="ts") in normalize_source(client, language="ts")
    assert normalize_source('export async function capturePortfolioSnapshots(', language="ts") in normalize_source(client, language="ts")
    assert '"/api/portfolio/snapshots/capture"' in client
    capture_body = re.search(
        r'"/api/portfolio/snapshots/capture"\s*,\s*\{([^{}]*)\}',
        code_without_comments(client),
    )
    assert capture_body is not None
    entries = parse_entries(capture_body[1], r"\s*(\w+)\s*:\s*([^,{}]+?)\s*(?:,\s*|$)")
    fields = dict(entries)
    assert len(entries) == len(fields), "duplicate capture field"
    assert fields == {"idempotency_key": "idempotencyKey", "challenge_id": "challengeID"}
    assert "deskPortfolioQuoteCodes" in panel
    assert panel.count("useQuoteOnlyStream({") == 2
    assert normalize_source('useQuoteOnlyStream({', language="ts") in normalize_source(desk_hook, language="ts")
    assert "/api/markets/realtime/stream" not in quote_hook
    assert "new EventSource" not in quote_hook
    assert "frame.axis === axis" in quote_hook
    # AUTH-04: the operator capture API stays (challenge-bound) but sends no bearer.
    assert "capturePortfolioSnapshots" in client
    assert "operatorOptions" not in client and "Bearer" not in client
    for source in (panel, client):
        assert "localStorage.setItem" not in source
        assert "sessionStorage.setItem" not in source
        assert "localStorage.getItem" not in source
        assert "sessionStorage.getItem" not in source


def test_generated_manifest_tracks_the_new_shared_mirrors_exactly():
    drift = _read(ROOT / "scripts" / "check-generated-drift.py")
    for frontend in ("strategy_builder",):
        expected = (
            "apps/open-trading-api/"
            f"{frontend}/frontend/src/generated/frontend-shared/nav/GlobalNavRail.tsx"
        )
        assert expected in drift


def test_global_rail_uses_flow_layout_at_both_responsive_modes():
    css = _read(SHARED / "design" / "primitives.css")

    assert ".ds-global-frame" in css
    assert "display: flex" in css
    assert ".ds-global-content" in css
    assert "flex-direction: column" in css
    assert "position: fixed" not in css[css.index("/* ── P5 전역 아이콘 레일"):css.index("/* ── 유틸")]
