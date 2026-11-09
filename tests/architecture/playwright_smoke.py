from pathlib import Path


from .conftest import normalize_source

from .ui_components_contracts import extract_ts_functions

ROOT = Path(__file__).resolve().parents[2]
SPECS = ROOT / "tests" / "e2e" / "specs"


def _read(name: str) -> str:
    return (SPECS / name).read_text(encoding="utf-8")


def test_playwright_suite_uses_only_promoted_ui_specs():
    names = {path.name for path in SPECS.glob("*.ts")}
    assert not {name for name in names if name.startswith("smoke.")}
    assert {
        "agents.desktop.spec.ts",
        "builder.desktop.spec.ts",
        "builder.mobile.spec.ts",
        "desks.desktop.spec.ts",
        "indices.desktop.spec.ts",
        "navigation-rail.spec.ts",
        "retired-routes.desktop.spec.ts",
        "satellites.desktop.spec.ts",
        "watch-bot.desktop.spec.ts",
        "watch-bot.mobile.spec.ts",
        "desks.mobile.spec.ts",
        "workspace.mobile.spec.ts",
    }.issubset(names)


def test_desktop_specs_cover_each_promoted_workspace():
    desks = _read("desks.desktop.spec.ts")
    assert "/trading/markets" in desks
    assert "/trading/markets/overseas-stock" in desks
    assert 'name: "통합"' not in desks  # 세션 배열로 J/NX/UN을 함께 검증한다.
    assert '"정규장", "NXT", "통합"' in desks
    # 미장은 수동 4세션 버튼 대신 서버의 활성 세션 권위와 불명 상태를 표시한다.
    assert normalize_source('toHaveAttribute("data-market", "us")', language="ts") in normalize_source(desks, language="ts")
    assert '[data-desk-us-authority-state]' in desks
    assert 'toContainText(' in desks
    assert '현재 세션 확인 불가|현재 .+|장 마감|현재 세션 미확인' in desks
    assert '"주간거래", "프리마켓", "정규장", "애프터마켓"' not in desks
    assert 'name: "데스크 설정"' in desks
    assert "종목 마스터파일" in desks
    assert "시세 인증" in desks

    assert "/trading/builder" in _read("builder.desktop.spec.ts")
    assert "/trading/watch-bot" in _read("watch-bot.desktop.spec.ts")
    assert "/watch-live/watch-bot" in _read("watch-bot.desktop.spec.ts")
    assert "/trading/markets/indices" in _read("indices.desktop.spec.ts")
    assert "/trading/markets/agents" in _read("agents.desktop.spec.ts")

    navigation = _read("navigation-rail.spec.ts")
    for path in (
        "/trading/markets",
        "/trading/markets/overseas-stock",
        "/trading/system/status",
        "/trading/builder",
        "/trading/markets/agents",
        "/trading/watch-bot",
        "/watch-live/watch-bot",
    ):
        assert path in navigation
    assert any(template["head"] == '[data-nav-id="' and len(template["spans"]) == 1
               and normalize_source(template["spans"][0]["expression"], language="ts") == normalize_source('route.id', language="ts")
               and template["spans"][0]["literal"] == '"]'
               for template in extract_ts_functions(navigation, templates=True))
    assert "TRACK_F_SCREENSHOT_DIR" in navigation
    assert "expectRailOutsideContent" in navigation


def test_retired_ui_routes_have_explicit_redirect_or_404_contracts():
    source = _read("retired-routes.desktop.spec.ts")
    for path in (
        "/trading/design-preview",
        "/trading/execute",
        "/trading/realtime",
        "/trading/markets/ops",
        "/trading/builder/wiki",
    ):
        assert path in source
    assert "toBe(307)" in source
    assert 'toBe("/trading/markets")' in source
    assert "toBe(404)" in source


def test_mutating_e2e_paths_are_opt_in_and_live_writes_are_absent():
    builder = _read("builder.desktop.spec.ts")
    agents = _read("agents.desktop.spec.ts")
    watch_bot = _read("watch-bot.desktop.spec.ts")
    builder_mobile = _read("builder.mobile.spec.ts")
    watch_bot_mobile = _read("watch-bot.mobile.spec.ts")
    desks_mobile = _read("desks.mobile.spec.ts")
    # W6 imports run in both projects through the offline suite. Its fixture
    # rejects every mutation not explicitly fulfilled by the spec.
    offline = (ROOT / "tests/e2e/support/n13-offline.ts").read_text(encoding="utf-8")
    assert 'from "../support/n13-offline"' in builder
    assert "builder.desktop.spec.ts" in builder_mobile
    assert "route.continue(" not in builder
    for route in (
        '**/api/workspace/strategy-builder/custom-strategies**',
        '**/custom-strategies/import',
        '**/api/strategies/execute',
        '**/dry-run/jobs',
    ):
        assert normalize_source(f'page.route("{route}",', language="ts") in normalize_source(builder, language="ts")
    assert normalize_source('if (method !== "GET") return { kind: "mutation" as const, pathname };', language="ts") in normalize_source(offline, language="ts")
    assert normalize_source('return route.fulfill(json({ error: "n13_mutation_not_owned_by_spec", path: match.pathname }, 451));', language="ts") in normalize_source(offline, language="ts")
    assert normalize_source('expect(counters.deniedMutations, "spec이 소유하지 않은 mutation").toBe(0);', language="ts") in normalize_source(offline, language="ts")
    assert 'AGENTS_MUTATION_E2E !== "1"' in agents
    assert 'WATCHBOT_DRY_MUTATION_E2E !== "1"' in watch_bot
    assert 'WATCHBOT_DRY_MUTATION_E2E !== "1"' in watch_bot_mobile
    assert 'DESK_ORDER_DRY_E2E !== "1"' in desks_mobile
    assert normalize_source('route("**/api/domestic-stock/order/execute"', language="ts") in normalize_source(desks_mobile, language="ts")
    assert normalize_source('confirmLiveHeader).toBeUndefined()', language="ts") in normalize_source(desks_mobile, language="ts")
    assert "WATCHBOT_LIVE_MUTATION_E2E" not in watch_bot
    assert "WATCHBOT_LIVE_MUTATION_E2E" not in watch_bot_mobile
    assert "X-Confirm-Live" not in watch_bot


def test_playwright_config_keeps_separate_desktop_and_mobile_projects():
    config = (ROOT / "tests" / "e2e" / "playwright.config.ts").read_text(
        encoding="utf-8"
    )
    assert 'name: "desktop-chromium"' in config
    assert 'name: "mobile-chromium"' in config
    assert "Pixel 7" in config


def test_mobile_specs_cover_navigation_layout_and_overflow_contracts():
    desks = _read("desks.mobile.spec.ts")
    workspace = _read("workspace.mobile.spec.ts")
    watch_bot = _read("watch-bot.mobile.spec.ts")
    builder = _read("builder.mobile.spec.ts")

    assert 'data-mobile-screen", "home"' in desks
    assert normalize_source('await page.goBack()', language="ts") in normalize_source(desks, language="ts")
    assert 'name: "주문 전송"' in desks
    assert "toBeDisabled()" in desks
    assert 'name: "전역 주요 화면"' in desks
    # Phase-3가 추가한 system-status와 portfolio를 포함한 전역 registry 12면이 정본이다.
    assert 'toHaveCount(13)' in desks
    assert 'page.locator(".ds-mobile-nav")' in desks
    assert 'getByTestId("desk-mobile-cta")' in desks
    # 모바일도 미장 세션 상태를 표시하고, 세션 영역과 페이지의 가로 넘침을 막는다.
    assert 'data-market", "us"' in desks
    assert '.ds-desk-mobile-sessions [data-desk-us-authority-state]' in desks
    assert '현재 세션 확인 불가|현재 .+|장 마감|현재 세션 미확인' in desks
    assert '"주간거래", "프리마켓", "정규장", "애프터마켓"' not in desks
    assert normalize_source('locator("[data-desk-chart-viewport]")', language="ts") in normalize_source(desks, language="ts")
    assert "toBeGreaterThanOrEqual(300)" in desks
    assert 'toBe("20000")' in desks
    assert "setViewportSize" in desks
    assert "beforeResize" in desks
    assert "expectNoPageOverflow" in desks

    assert ".ds-indices-workbench-grid.has-panel" in workspace
    assert ".ds-indices-side-panel" in workspace
    assert ".ds-indices-chart-shell.is-expanded" in workspace
    assert 'name: "도구"' in workspace
    assert "agents-runs-mobile-cards" in workspace
    assert 'toBe("1200")' in workspace
    assert 'link[rel="manifest"]' in workspace
    assert "/watch-live/watch-bot" in workspace
    assert "getRegistrations" in workspace
    assert "/trading/builder" in workspace
    assert "/trading/watch-bot" in workspace
    assert "__mytradingdeskSheet" in workspace
    assert normalize_source('await page.goBack()', language="ts") in normalize_source(workspace, language="ts")
    assert "expectNoPageOverflow" in workspace


    assert ".ds-watchbot-job-card-table" in watch_bot
    assert ".ds-watchbot-stock-card-table" in watch_bot
    assert 'name: "킬스위치 확인"' in watch_bot
    assert 'name: "모바일 E2E 잡 모의 작업 확인"' in watch_bot
    assert 'name: "취소", exact: true' in watch_bot
    assert 'name: "실행", exact: true' in watch_bot

    assert "builder.desktop.spec.ts" in builder
    builder = _read("builder.desktop.spec.ts")
    assert "yamlFile(isMobile)" in builder
    assert normalize_source('getByLabel("YAML 파일", { exact: true }).setInputFiles(yamlFile(isMobile))', language="ts") in normalize_source(builder, language="ts")
    assert 'getByLabel("YAML 붙여넣기")' in builder
    assert normalize_source('getByRole("button", { name: "새 전략", exact: true })).toHaveCount(0)', language="ts") in normalize_source(builder, language="ts")
    assert normalize_source('getByRole("tab")).toHaveCount(0)', language="ts") in normalize_source(builder, language="ts")
