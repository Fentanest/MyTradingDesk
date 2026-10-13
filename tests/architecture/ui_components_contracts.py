"""Repository layout contracts for split UI/backend regression surfaces.

P4b conclusion: LEAN's GatewayClient is now control-plane only, so the former
broker-history payload/response support tree is retired. The historical-store
provider contract and explicit absence tests replace it; keeping the old fixture
inventory was rejected because it would describe entrypoints production removed.

N13 conclusion: DeskResizable keeps the former maxHeight contract by default,
while the order-book-only contentMinimum path separates preferred and applied
height. Pinning the old JSX shorthand was rejected because it would hide that
opt-in ownership boundary instead of checking it.
"""

from __future__ import annotations

import json
import re
import shlex
import subprocess
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).resolve().parents[2]


def extract_ts_functions(source_path: Path) -> dict[str, dict[str, list[str]]]:
    """Read TypeScript function-body calls and delete targets from its AST."""
    script = ROOT / "tests/architecture/ts_ast_extract.mjs"
    try:
        result = subprocess.run(
            ["node", str(script), str(source_path)],
            capture_output=True,
            text=True,
            check=False,
        )
    except FileNotFoundError as error:
        raise AssertionError("Node.js is required for the TypeScript AST contract") from error
    assert result.returncode == 0, f"TypeScript AST extraction failed: {result.stderr}"
    return json.loads(result.stdout)["functions"]


def assert_market_rules_reset_contract(source_path: Path) -> None:
    functions = extract_ts_functions(source_path)
    kr_reset = functions.get("resetKrOverlay")
    common_reset = functions.get("resetCommonOverlay")
    assert kr_reset is not None, "missing resetKrOverlay declaration"
    assert common_reset is not None, "missing resetCommonOverlay declaration"
    assert "resetCommonOverlay" in kr_reset["calls"], "KR reset must call common reset"
    assert "next.orderbookMeta" in common_reset["deletes"], (
        "common reset must delete orderbookMeta"
    )
    assert "next.tiles" in common_reset["deletes"], "common reset must delete tiles"


def test_0441_desk_uses_official_net_ranking_and_types_gross_values_unsupported():
    # 구 투자자 집계 래퍼 화면 삭제 — 승격된 정식 보드(/markets/investor-aggregates)로 이관.
    # 0441 전용 공개 TR은 없다. 공식 0440 tuple의 ETC=2 순위로 기관 순수량 표를
    # 복원하되, 응답에 없는 gross 절대 매수/매도 수량은 typed unsupported로 둔다.
    desk_page = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "app"
        / "markets"
        / "investor-aggregates"
        / "page.tsx"
    ).read_text(encoding="utf-8")
    desk_handler = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "handlers"
        / "market_investor_aggregate_desk.go"
    ).read_text(encoding="utf-8")

    assert '"기관계 순수량", "현재가", "전일대비", "등락률", "거래량"' in desk_page
    assert "{s0441.note}" in desk_page
    assert '"absolute_values_unsupported_reason": "gross_buy_sell_not_in_official_response"' in desk_handler
    assert "0441 전용 공개 TR은 없습니다." in desk_handler
    assert "순매수상위" in desk_page
    assert "순매도상위" in desk_page


def test_investor_aggregate_desk_supports_kosdaq_scope_without_folding_to_kospi():
    """KOSDAQ scope 는 KOSPI 로 접지 않는다 — KIS FHPTJ04400000 업종코드 1001
    (공식 예제 문서화 값) 지원이므로 정규화/입력코드 분기가 유지돼야 한다."""
    desk_handler = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "handlers"
        / "market_investor_aggregate_desk.go"
    ).read_text(encoding="utf-8")

    # scope 정규화가 KOSDAQ 을 별도 값으로 유지한다.
    assert '"KOSDAQ", "KQ", "1001"' in desk_handler
    # KIS 0440 공식 예제의 업종코드 1001(코스닥) 분기.
    assert 'return "1001"' in desk_handler
    # 자동 KIS 호출은 full six-field query builder와 exact query allowlist를 함께 쓴다.
    assert 'investorAggregateKISQuery(scope, metric, direction, "0")' in desk_handler
    assert "validKISInvestorQuery(kisInvestorAggregatePath" in desk_handler


def test_investor_trade_by_stock_daily_proxy_keeps_documented_blank_params_optional():
    generated_quote = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "handlers"
        / "generated_domestic_stock_quote.go"
    ).read_text(encoding="utf-8")

    assert 'g.Get("/investor-trade-by-stock-daily"' in generated_quote
    assert 'AnyQueryParam("", "FID_ORG_ADJ_PRC", "fid_org_adj_prc")' in generated_quote
    assert 'AnyQueryParam("", "FID_ETC_CLS_CODE", "fid_etc_cls_code")' in generated_quote


def test_investor_time_trend_t1602_is_wired_end_to_end():
    """LS t1602(시간대별투자자매매추이) 종단 배선 계약 — 코어엔진 연속조회
    fetch → /api/ls/investor-time-trend → 게이트웨이 /api/markets/
    investor-time-trend(60s 캐시) → 데스크 수급 탭 시간대별 곡선(DeskSeriesChart
    재사용, 0403 스냅샷 바 유지). 단위 근거: t1602 금액 == t1665 sa_xx(백만원)
    실측 일치(2026-07-31) → 프론트는 억원 환산."""
    ls_rest = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "core-engine-rust"
        / "src"
        / "ls_rest.rs"
    ).read_text(encoding="utf-8")
    ls_api = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "core-engine-rust"
        / "src"
        / "ls_api.rs"
    ).read_text(encoding="utf-8")
    core_main = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "core-engine-rust"
        / "src"
        / "main.rs"
    ).read_text(encoding="utf-8")
    gateway_handler = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "handlers"
        / "market_investor_time_trend.go"
    ).read_text(encoding="utf-8")
    gateway_trends = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "handlers"
        / "market_trends.go"
    ).read_text(encoding="utf-8")
    kr_live = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "kr.ts"
    ).read_text(encoding="utf-8")
    flow_panel = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "DeskFlowPanel.tsx"
    ).read_text(encoding="utf-8")

    # 코어엔진: t1602 연속조회 fetch + 핸들러 + 라우트.
    assert "fetch_investor_time_trend" in ls_rest
    assert '"t1602InBlock"' in ls_rest
    assert "pub(crate) async fn ls_investor_time_trend" in ls_api
    assert '.route("/api/ls/investor-time-trend", get(ls_investor_time_trend))' in core_main
    # 게이트웨이: 60s 캐시(프론트 폴링 ≥60s 규약) 뒤에서만 LS 를 태운다.
    assert "investorTimeTrendCacheTTL = 60 * time.Second" in gateway_handler
    assert '"/api/ls/investor-time-trend?"' in gateway_handler
    assert 'g.Get("/investor-time-trend", marketInvestorTimeTrend(d))' in gateway_trends
    # 프론트: 곡선 매핑(억원 환산) + DeskSeriesChart 재사용, 스냅샷 바 공존.
    assert "getInvestorTimeTrend" in kr_live
    assert "marketInvestorIntradaySeries" in kr_live
    assert "marketInvestorIntradaySeries" in flow_panel
    assert "DeskSeriesChart" in flow_panel
    assert "marketInvestorToday" in flow_panel


def test_domestic_live_feed_session_resolution_never_switches_the_selected_axis():
    live = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "kr.ts"
    ).read_text(encoding="utf-8")

    assert "function selectedSessionMarket" in live
    assert 'session !== "J" && session !== "NX" && session !== "UN"' in live
    assert "return [session];" in live
    assert "sessionFallbackMarkets" not in live
    assert 'if (feedMode === "krx") return "J";' in live
    assert 'if (feedMode === "nxt") return "NX";' in live
    assert 'if (feedMode === "unified") return "UN";' in live
    assert "비어 있다는 사실은 다른 거래소/세션 값을" in live


def test_domestic_integrated_session_invariants_keep_selected_context_and_split_cache():
    live_dir = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
    )
    live = (live_dir / "kr.ts").read_text(encoding="utf-8")
    hook = (live_dir / "useDeskLiveData.ts").read_text(encoding="utf-8")
    session_overlay = (live_dir / "session-overlay.ts").read_text(encoding="utf-8")
    rules_path = live_dir / "market-rules.ts"
    rules = rules_path.read_text(encoding="utf-8")

    assert "const key =" in live
    assert "priceCache.get(key)" in live
    assert "const streamContextKey =" in hook
    assert "streamContextRef.current = streamContextKey" in hook
    assert "세션 탭 전환" in hook
    assert "setLiveState(EMPTY_LIVE_STATE)" in hook
    assert "sparkStore.clear()" in hook
    assert "setOverlay((prev) => resetOverlayForSessionChange(prev, rules))" in hook
    assert "return rules.resetOverlayOnSessionChange(prev)" in session_overlay
    assert "resetOverlayOnSessionChange: resetKrOverlay" in rules
    assert_market_rules_reset_contract(rules_path)
    assert "장 마감/세션 공백이어도 선택 세션을 다른 축으로 바꾸지 않는다" in live


MARKET_RULES_DISCRIMINATION_CASES = (
    ("baseline", True),
    ("kr_copy", False),
    ("remove_orderbook_meta", False),
    ("remove_tiles", False),
    ("comment_kr_call", False),
    ("comment_orderbook_meta", False),
    ("comment_tiles", False),
    ("kr_comment_close", True),
    ("cross_function_comment_braces", False),
    ("nested_block", True),
    ("regex_kr_call", False),
    ("regex_orderbook_meta", False),
    ("regex_cross_function_braces", False),
    ("regex_close_brace", True),
    ("nested_template_kr_call", False),
    ("nested_template_tiles", False),
    ("template_interpolation_tiles", True),
)

MARKET_RULES_FAILURE_MESSAGES = {
    "kr_copy": "KR reset must call common reset",
    "comment_kr_call": "KR reset must call common reset",
    "cross_function_comment_braces": "KR reset must call common reset",
    "regex_kr_call": "KR reset must call common reset",
    "regex_cross_function_braces": "KR reset must call common reset",
    "nested_template_kr_call": "KR reset must call common reset",
    "remove_orderbook_meta": "common reset must delete orderbookMeta",
    "comment_orderbook_meta": "common reset must delete orderbookMeta",
    "regex_orderbook_meta": "common reset must delete orderbookMeta",
    "remove_tiles": "common reset must delete tiles",
    "comment_tiles": "common reset must delete tiles",
    "nested_template_tiles": "common reset must delete tiles",
}


def market_rules_discrimination_source(source: str, case: str) -> str:
    def replace_once(before: str, after: str) -> None:
        nonlocal source
        assert source.count(before) >= 1, f"missing mutation anchor: {before}"
        source = source.replace(before, after, 1)

    if case in {"kr_copy", "comment_kr_call", "cross_function_comment_braces"}:
        replacement = (
            "  // const next = resetCommonOverlay(overlay);\n"
            "  const next = { ...overlay };"
            if case == "comment_kr_call"
            else "  const next = { ...overlay };"
        )
        replace_once("  const next = resetCommonOverlay(overlay);", replacement)
    if case in {"remove_orderbook_meta", "comment_orderbook_meta"}:
        replace_once(
            "  delete next.orderbookMeta;",
            "  // delete next.orderbookMeta;" if case == "comment_orderbook_meta" else "",
        )
    if case in {"remove_tiles", "comment_tiles"}:
        replace_once(
            "  delete next.tiles;",
            "  // delete next.tiles;" if case == "comment_tiles" else "",
        )
    if case in {"kr_comment_close", "cross_function_comment_braces"}:
        replace_once(
            "function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {\n",
            "function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {\n"
            + ("  // }\n" if case == "kr_comment_close" else "  // {\n"),
        )
    if case == "cross_function_comment_braces":
        replace_once(
            "function krExpectedAxis(",
            "// }\nfunction krExpectedAxis(",
        )
    if case == "nested_block":
        replace_once(
            "  const next = resetCommonOverlay(overlay);",
            "  if (true) { const nested = { value: 1 }; void nested; }\n"
            "  const next = resetCommonOverlay(overlay);",
        )
    if case in {"regex_kr_call", "nested_template_kr_call"}:
        fake_call = (
            "  void /const next = resetCommonOverlay(overlay)/;\n"
            if case == "regex_kr_call"
            else "  void `outer ${`const next = resetCommonOverlay(overlay)`}`;\n"
        )
        replace_once(
            "  const next = resetCommonOverlay(overlay);",
            fake_call + "  const next = { ...overlay };",
        )
    if case == "regex_orderbook_meta":
        replace_once(
            "  delete next.orderbookMeta;",
            "  void /delete next.orderbookMeta/;",
        )
    if case in {"nested_template_tiles", "template_interpolation_tiles"}:
        replacement = (
            "  void `outer ${`delete next.tiles`}`;"
            if case == "nested_template_tiles"
            else "  void `outer ${`inner ${delete next.tiles}`}`;"
        )
        replace_once("  delete next.tiles;", replacement)
    if case in {"regex_cross_function_braces", "regex_close_brace"}:
        replace_once(
            "function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {\n",
            "function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {\n"
            + ("  void /[{]/;\n" if case == "regex_cross_function_braces" else "  void /[}]/;\n"),
        )
    if case == "regex_cross_function_braces":
        replace_once(
            "  const next = resetCommonOverlay(overlay);",
            "  const next = { ...overlay };",
        )
        replace_once("function krExpectedAxis(", "void /[}]/;\nfunction krExpectedAxis(")
    assert case in {name for name, _ in MARKET_RULES_DISCRIMINATION_CASES}
    return source


@pytest.mark.parametrize(("case", "should_pass"), MARKET_RULES_DISCRIMINATION_CASES)
def test_market_rules_reset_contract_discriminates_syntax_cases(
    tmp_path: Path, case: str, should_pass: bool
):
    rules_path = (
        ROOT / "apps/open-trading-api/strategy_builder/frontend/src/components"
        / "markets/shared/desk/live/market-rules.ts"
    )
    mutated_path = tmp_path / "market-rules.ts"
    mutated_path.write_text(market_rules_discrimination_source(
        rules_path.read_text(encoding="utf-8"), case
    ), encoding="utf-8")
    if should_pass:
        assert_market_rules_reset_contract(mutated_path)
    else:
        with pytest.raises(AssertionError, match=MARKET_RULES_FAILURE_MESSAGES[case]):
            assert_market_rules_reset_contract(mutated_path)


def test_market_rules_reset_contract_fails_when_node_is_unavailable(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
):
    monkeypatch.setenv("PATH", str(tmp_path))
    with pytest.raises(AssertionError, match="Node.js is required"):
        extract_ts_functions(tmp_path / "market-rules.ts")


def test_desk_live_visibility_guard_pauses_polls_and_reconnects_every_stream():
    hook = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "useDeskLiveData.ts"
    ).read_text(encoding="utf-8")

    assert 'const HIDDEN_VISIBILITY_STATE: DocumentVisibilityState = "hidden"' in hook
    assert "useSyncExternalStore(" in hook
    assert "let skippedHidden = false" in hook
    assert "void run(true)" in hook
    assert 'document.addEventListener("visibilitychange", onVisibility)' in hook
    assert 'document.removeEventListener("visibilitychange", onVisibility)' in hook
    assert "const streamReady = ready && pageVisible" in hook
    quote_hook = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "useQuoteOnlyStream.ts"
    ).read_text(encoding="utf-8")
    assert "useQuoteOnlyStream({" in hook
    assert "enabled: streamReady" in hook
    assert "const close = openStream(" in quote_hook
    assert "return () => {" in quote_hook
    assert "close();" in quote_hook
    assert 'document.addEventListener("visibilitychange"' in quote_hook
    assert "!pageVisible" in quote_hook
    for stream in (
        "adapter.openOrderbookStream(",
        "adapter.openTapeStream(",
        "adapter.openFlowStream(",
        "adapter.openNoticeStream(",
    ):
        assert stream in hook
    assert hook.count("if (!streamReady") >= 5
    assert "quoteStreamAlive: pageVisible && streamAlive.quote" in hook
    assert "bookStreamAlive: pageVisible && streamAlive.book" in hook


def test_shared_design_tokens_document_the_only_responsive_breakpoints():
    open_api = ROOT / "apps" / "open-trading-api"
    source = (open_api / "frontend-shared" / "src" / "design" / "tokens.css").read_text(
        encoding="utf-8"
    )

    for contract in (
        "1180px — 좁은 데스크톱 레이아웃 예외",
        "900px — 모바일 주 분기",
        "600px — 모바일 밀도 분기",
        "새 경계값을 발명하지 말고",
    ):
        assert contract in source

    for frontend in ("strategy_builder/frontend",):
        generated = (
            open_api
            / frontend
            / "src"
            / "generated"
            / "frontend-shared"
            / "design"
            / "tokens.css"
        ).read_text(encoding="utf-8")
        assert generated == source


def test_frontends_use_the_shared_icon_boundary():
    open_api = ROOT / "apps" / "open-trading-api"
    shared = open_api / "frontend-shared" / "src" / "ui" / "icons.tsx"
    source = shared.read_text(encoding="utf-8")

    assert "size = ICON_SIZES.md" in source
    assert "strokeWidth = 1.75" in source
    assert 'from "lucide-react"' in source

    for frontend in ("strategy_builder/frontend",):
        app_source = open_api / frontend / "src"
        generated = app_source / "generated" / "frontend-shared" / "ui" / "icons.tsx"
        assert generated.read_text(encoding="utf-8") == source

        offenders = []
        for path in app_source.rglob("*.tsx"):
            if "generated" in path.relative_to(app_source).parts:
                continue
            if 'from "lucide-react"' in path.read_text(encoding="utf-8"):
                offenders.append(path.relative_to(app_source).as_posix())
        assert offenders == []


def test_frontend_hex_colors_live_in_shared_design_tokens():
    open_api = ROOT / "apps" / "open-trading-api"
    hex_color = re.compile(r"#[0-9A-Fa-f]{3}(?:[0-9A-Fa-f]{3})?\b")

    offenders = []
    for frontend in ("strategy_builder/frontend",):
        app_source = open_api / frontend / "src"
        for suffix in ("*.ts", "*.tsx", "*.css"):
            for path in app_source.rglob(suffix):
                if "generated" in path.relative_to(app_source).parts:
                    continue
                if hex_color.search(path.read_text(encoding="utf-8")):
                    offenders.append(path.relative_to(open_api).as_posix())

    assert offenders == []


def test_mobile_sheet_history_preserves_next_state_and_consumes_navigation_marker():
    frontend = ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend" / "src"
    hook = (frontend / "hooks" / "useSheetHistory.ts").read_text(encoding="utf-8")
    nav = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "frontend-shared"
        / "src"
        / "nav"
        / "GlobalNavRail.tsx"
    ).read_text(encoding="utf-8")
    shell = (
        frontend
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "mobile"
        / "DeskMobileShell.tsx"
    ).read_text(encoding="utf-8")

    for contract in (
        'SHEET_HISTORY_STATE_KEY = "__mytradingdeskSheet"',
        "stateWithSheetMarker(window.history.state, sheetId)",
        'window.addEventListener("popstate", onPopState)',
        "window.history.back()",
        "closeSheetForNavigation",
        "navigateAfterPopRestore(navigate)",
        "window.requestAnimationFrame(() => {",
        "window.requestAnimationFrame(navigate)",
        "replaceSheetForNavigation",
        "stateWithoutSheetMarker(window.history.state)",
    ):
        assert contract in hook
    assert "if (onNavigate) onNavigate(navigate)" in nav
    assert "window.location.assign(href)" in nav
    assert "onNavigate?: (navigate: () => void) => void" in nav
    assert "symbolScreen.open ? symbolScreen.replaceSheetForNavigation : undefined" in shell
    assert "MobileWorkspaceNav" not in shell


def test_mobile_desk_shell_reuses_controller_and_does_not_reimplement_sessions():
    frontend = ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend" / "src"
    desk = frontend / "components" / "markets" / "shared" / "desk"
    page = (desk / "DeskPage.tsx").read_text(encoding="utf-8")
    mobile_dir = desk / "mobile"
    mobile_sources = sorted((*mobile_dir.glob("*.ts"), *mobile_dir.glob("*.tsx")))
    sources = "\n".join(path.read_text(encoding="utf-8") for path in mobile_sources)

    for name in (
        "DeskMobileShell.tsx",
        "DeskMobileHome.tsx",
        "DeskMobileSymbol.tsx",
        "DeskMobileTicketSheet.tsx",
    ):
        assert (mobile_dir / name).is_file()
    assert "const controller = useDeskController" in page
    assert 'keyboardShortcuts: viewportMode === "desktop"' in page
    assert '<DeskMobileShell' in page
    assert '<DeskLayout' in page
    assert page.count("<DeskSettingsModal") == 1
    assert 'tabs={tabsFor(P.hasFlow, "mobile")}' in page

    for forbidden in (
        "sessionFallbackMarkets",
        '"J"',
        '"NX"',
        '"UN"',
        '"정규장"',
        '"NXT"',
        '"통합"',
        '"주간거래"',
        '"프리마켓"',
        '"애프터마켓"',
        "America/New_York",
        "buildUsSessionTabs",
        "describeMarketStatus",
        "US_SESSION",
        "+13",
        "+14",
    ):
        assert forbidden not in sources
    assert 'useSheetHistory("desk-symbol")' in sources
    assert "DeskOrderActivityPanel" in sources
    assert "requestConfirmation" in sources
    assert "DeskTradePanel" in sources

    symbol = (mobile_dir / "DeskMobileSymbol.tsx").read_text(encoding="utf-8")
    home = (mobile_dir / "DeskMobileHome.tsx").read_text(encoding="utf-8")
    panels = (desk / "DeskPanels.tsx").read_text(encoding="utf-8")
    resizable = (desk / "DeskResizable.tsx").read_text(encoding="utf-8")
    feature_panels = (desk / "DeskFeaturePanels.tsx").read_text(encoding="utf-8")
    financials = (desk / "DeskFinancialsPanel.tsx").read_text(encoding="utf-8")
    flow = (desk / "DeskFlowPanel.tsx").read_text(encoding="utf-8")
    css = (frontend / "app" / "globals.css").read_text(encoding="utf-8")
    assert symbol.count("resizable={false}") == 3
    assert "disabled?: boolean" in resizable
    assert "if (props.disabled) return <>{props.children}</>" in resizable
    assert "disabled={!resizable}" in feature_panels
    assert financials.count("disabled={!resizable}") == 2
    assert flow.count("disabled={!resizable}") == 2
    assert ".ds-desk-mobile-info .ds-table-tall {" in css
    assert "overflow-x: auto" in css
    assert ".ds-desk-mobile-info .ds-table-tall > .ds-table { min-width: 720px; }" in css
    assert ".ds-mobile-menu-head > .ds-icon-btn { width: 44px; height: 44px; }" in css
    assert ".ds-desk-mobile-symbol-title-row > .ds-badge { min-height: 44px;" in css
    assert "D7의 유일한 32px 예외" in css
    assert '<nav className="ds-mobile-market-switch" aria-label="시장 선택">' in home
    assert home.count("aria-current=") == 2
    assert "onSelectPrice?.(a.px)" in panels
    assert "onSelectPrice?.(b.px)" in panels
    assert "onSelectPrice?.(a.px," not in panels
    assert "onSelectPrice?.(b.px," not in panels
    price_handler = symbol.split("const openTicketAtPrice", 1)[1].split("return (", 1)[0]
    assert "setSide" not in price_handler
    assert "color: white" not in css


def test_mobile_desk_chart_keeps_the_40dvh_floor_without_important():
    css = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "app"
        / "globals.css"
    ).read_text(encoding="utf-8")
    exact_rules = re.findall(
        r"(?ms)^\s*\[data-desk-chart-viewport\]\s*\{(?P<body>[^}]*)\}",
        css,
    )
    matching = [body for body in exact_rules if "min-height: max(40dvh, 320px)" in body]
    assert matching
    assert all("!important" not in body for body in matching)


def test_frontend_test_script_collects_every_tracked_typescript_test():
    frontend = (
        ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend"
    )
    package = json.loads((frontend / "package.json").read_text(encoding="utf-8"))
    test_script = package["scripts"]["test"]
    globs = [token for token in shlex.split(test_script) if "*.test.ts" in token]
    assert globs

    tests = [
        path
        for suffix in ("*.test.ts", "*.test.tsx")
        for path in (frontend / "src").rglob(suffix)
        if "generated" not in path.relative_to(frontend).parts
    ]
    unmatched = [
        path.relative_to(frontend).as_posix()
        for path in tests
        if not any(path.relative_to(frontend).match(pattern) for pattern in globs)
    ]
    assert not unmatched, unmatched

def test_retired_routes_are_gone_and_desk_settings_keeps_required_operations():
    frontend = ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend"
    source = frontend / "src"
    settings = (
        source
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "DeskSettingsModal.tsx"
    ).read_text(encoding="utf-8")

    for retired in [
        source / "app" / "execute",
        source / "app" / "realtime",
        source / "app" / "markets" / "ops",
        source / "app" / "design-preview",
        source / "components" / "auth",
    ]:
        assert not retired.exists(), retired

    assert "collectMasterFiles" in settings
    assert 'login("prod")' in settings
    assert "마스터파일 수집/갱신" in settings
    assert "한국투자증권 실전 시세 인증" in settings


def test_order_surfaces_keep_dry_run_controls():
    desk_page = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "DeskPage.tsx"
    ).read_text(encoding="utf-8")
    shared_trade_panel = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "DeskTradePanel.tsx"
    ).read_text(encoding="utf-8")
    desk_controller = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "useDeskController.ts"
    ).read_text(encoding="utf-8")
    assert "useDeskController(market," in desk_page
    assert "useDeskOrderController" in desk_controller
    assert "controller={orderController}" in desk_page
    assert "executeOrder(request, mutationOptions)" in shared_trade_panel
    assert "dry-run only" in shared_trade_panel
    assert "실전 보호 헤더" in shared_trade_panel
    assert '"X-Confirm-Live": "yes"' in shared_trade_panel
    assert "postDaytimeOrder(" in shared_trade_panel
    assert "postOrderResv(" in shared_trade_panel
    assert "currentCapability.value.reservation" in shared_trade_panel
    assert 'usRoute.route === "order-resv" && provider !== "kis"' not in shared_trade_panel
    assert "modifyOrder(" in shared_trade_panel
    assert "cancelOrder(" in shared_trade_panel


def test_formal_market_routes_use_live_desk_and_legacy_desk_is_removed_after_tick_gate():
    frontend = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
    )
    domestic_page = (frontend / "src" / "app" / "markets" / "page.tsx").read_text(
        encoding="utf-8"
    )
    overseas_page = (
        frontend / "src" / "app" / "markets" / "overseas-stock" / "page.tsx"
    ).read_text(encoding="utf-8")
    layout = (frontend / "src" / "app" / "layout.tsx").read_text(encoding="utf-8")
    measure_script = (ROOT / "scripts" / "desk-realtime-measure.mjs").read_text(
        encoding="utf-8"
    )
    desk_chart = (
        frontend
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "DeskChartPanel.tsx"
    ).read_text(encoding="utf-8")
    desk_layout = (
        frontend
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "DeskLayout.tsx"
    ).read_text(encoding="utf-8")
    desk_page = (
        frontend
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "DeskPage.tsx"
    ).read_text(encoding="utf-8")
    viewport_hook = (frontend / "src" / "hooks" / "useViewportMode.ts").read_text(
        encoding="utf-8"
    )
    watch_bot_chart = (
        frontend
        / "src"
        / "components"
        / "board"
        / "watch-bot"
        / "WatchBotStockChart.tsx"
    ).read_text(encoding="utf-8")
    globals_css = (frontend / "src" / "app" / "globals.css").read_text(
        encoding="utf-8"
    )

    assert '<DeskPage market="kr"' in domestic_page
    assert '<DeskPage market="us"' in overseas_page
    assert "mock=" not in domestic_page
    assert "mock=" not in overseas_page
    assert not (frontend / "src" / "app" / "design-preview").exists()
    assert not (
        frontend
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "preview-mock.ts"
    ).exists()
    assert not (frontend / "src" / "app" / "markets" / "[market]" / "page.tsx").exists()
    assert not (frontend / "src" / "components" / "markets" / "MarketWorkbench.tsx").exists()
    # 장중 게이트 합격 후 구 데스크 표현 계층과 전용 훅·헬퍼를 철거한다.
    assert not (frontend / "src" / "components" / "markets" / "SubscribedStocksPage.tsx").exists()
    assert not (frontend / "src" / "components" / "markets" / "OverseasStocksPage.tsx").exists()
    assert not (frontend / "src" / "components" / "markets" / "domestic").exists()
    assert not (frontend / "src" / "components" / "markets" / "overseas").exists()
    assert "md:tick:${code}" in measure_script
    assert "md:obtick:${code}" in measure_script
    assert "currentPriceAtLeast80PctOfServerTransitions" in measure_script
    assert "bestLevelAtLeast100Changes" in measure_script
    assert "export const viewport: Viewport" in layout
    assert 'viewportFit: "cover"' in layout
    assert "color: VIEWPORT_THEME_COLORS.light" in layout
    assert "color: VIEWPORT_THEME_COLORS.dark" in layout
    for chart in (desk_chart, watch_bot_chart):
        assert "horzTouchDrag: true" in chart
        assert "vertTouchDrag: false" in chart
        assert "pinch: true" in chart
        assert "trackingMode: { exitMode: 1" in chart
    assert 'className="ds-data-xs ds-desk-chart-readout"' in desk_chart
    assert ".ds-desk-chart-readout" in globals_css
    assert "transform: translateX(-50%)" in globals_css
    assert (
        "useSyncExternalStore(subscribe, getViewportSnapshot, getViewportServerSnapshot)"
        in viewport_hook
    )
    assert 'return "desktop"' in viewport_hook
    assert 'viewportMode === "mobile"' in desk_page
    assert '<DeskMobileShell' in desk_page
    assert '<DeskLayout' in desk_page
    assert 'viewportMode' not in desk_layout


def test_domestic_code_normalization_stays_canonical_across_watchlist_and_orderbook():
    helper = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "lib"
        / "domestic-stock-code.ts"
    ).read_text(encoding="utf-8")
    orderbook_adapter = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "kr.ts"
    ).read_text(encoding="utf-8")
    # 구 구독 설정 액션 훅 삭제 — 승격된 /markets/watchlist 데이터 계층
    # (watchlist-preview-model.ts, useWatchlistPreview)으로 이관. 국장 검색 후보 키와
    # 추가 payload 모두 A+6자리 정규화를 거쳐야 한다는 가드는 동일.
    watchlist_preview_model = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "app"
        / "markets"
        / "watchlist"
        / "watchlist-preview-model.ts"
    ).read_text(encoding="utf-8")

    assert "digits.length > 6" in helper
    assert "digits.slice(-6)" not in helper
    assert "normalizeDomesticStockCode(ctx.code)" in orderbook_adapter
    assert "normalizeDomesticStockCodeWithPrefix(symbol.code)" in watchlist_preview_model
    assert "normalizeDomesticStockCodeWithPrefix(candidate.symbol.code)" in watchlist_preview_model


def test_watchlists_and_symbol_search_stay_volume_backed_and_bootstrap_catalog():
    domestic_watchlist_hook = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "hooks"
        / "useWatchlist.ts"
    ).read_text(encoding="utf-8")
    overseas_watchlist_hook = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "hooks"
        / "useOverseasWatchlist.ts"
    ).read_text(encoding="utf-8")
    symbols_api = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "lib"
        / "api"
        / "symbols.ts"
    ).read_text(encoding="utf-8")

    assert "getDomesticTrendWatchlist" in domestic_watchlist_hook
    assert "syncDomesticTrendWatchlist(nextEntries)" in domestic_watchlist_hook
    assert "readCachedWatchlistEntries" in domestic_watchlist_hook
    assert "persistCachedWatchlistEntries" in domestic_watchlist_hook
    assert "isDefaultWatchlistEntries(remoteEntries)" in domestic_watchlist_hook
    assert "getOverseasTrendWatchlist" in overseas_watchlist_hook
    assert "syncOverseasTrendWatchlist(nextEntries)" in overseas_watchlist_hook
    assert "readCachedWatchlistEntries" in overseas_watchlist_hook
    assert "persistCachedWatchlistEntries" in overseas_watchlist_hook
    assert "ensureSymbolCatalogReady" in symbols_api
    assert "collectMasterFiles()" in symbols_api
    assert "return fetchSymbolSearch(query, limit, exchange);" in symbols_api


def test_browser_only_audit_items_now_use_workspace_volume_endpoints():
    gateway_main = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "main.go"
    ).read_text(encoding="utf-8")
    workspace_handler = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "handlers"
        / "workspace_state.go"
    ).read_text(encoding="utf-8")
    builder_storage = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "lib"
        / "builder"
        / "storage.ts"
    ).read_text(encoding="utf-8")
    assert "RegisterWorkspaceState(api.Group(\"/workspace\"), deps)" in gateway_main
    assert "/strategy-builder/custom-strategies" in workspace_handler
    assert "/strategy-builder/execute-stocks" in workspace_handler
    assert "/backtester/stocks" not in workspace_handler
    assert "strategy-builder/custom-strategies" in workspace_handler
    assert "strategy-builder/execute-stocks" in workspace_handler
    assert "listBuilderCustomStrategies" in builder_storage
    assert "syncBuilderCustomStrategies" in builder_storage


def test_indices_route_uses_the_ds_workbench_and_legacy_surface_is_removed():
    frontend = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
    )
    route = (frontend / "src" / "app" / "markets" / "indices" / "page.tsx").read_text(
        encoding="utf-8"
    )
    board = (
        frontend
        / "src"
        / "components"
        / "board"
        / "indices"
        / "IndicesWorkbenchPage.tsx"
    ).read_text(encoding="utf-8")

    assert "IndicesWorkbenchPage" in route
    assert not (frontend / "src" / "app" / "design-preview").exists()
    assert 'active="/markets/indices"' in board
    assert not (frontend / "src" / "components" / "markets" / "IndicesRealtimePage.tsx").exists()
    assert not (frontend / "src" / "components" / "markets" / "IndicesOverlayChart.tsx").exists()
    assert not (frontend / "src" / "app" / "design-preview" / "indices" / "IndicesPreviewChart.tsx").exists()


def test_indices_workbench_keeps_chart_tools_session_colors_and_batched_polling():
    frontend = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
    )
    board = (
        frontend
        / "components"
        / "board"
        / "indices"
        / "IndicesWorkbenchPage.tsx"
    ).read_text(encoding="utf-8")
    chart = (
        frontend
        / "components"
        / "board"
        / "indices"
        / "IndicesWorkbenchChart.tsx"
    ).read_text(encoding="utf-8")
    data = (frontend / "lib" / "boards" / "indices-data.ts").read_text(
        encoding="utf-8"
    )

    for contract in (
        'value: "intraday"',
        'value: "D"',
        'setChartType("candles")',
        'setChartType("line")',
        'setTool("horizontal-line")',
        'setClearDrawingsToken',
        '"ma20"',
        '"ma200"',
        'fetchSectorSeries',
        'toggleOverlay(key, row.name)',
        'document.visibilityState !== "hidden"',
        "Promise.allSettled",
    ):
        assert contract in board
    assert 'data-market={def.region === "overseas" ? "us" : "kr"}' in board
    assert 'market={activeMarket}' in board
    assert 'directionColors("dark", market)' in chart
    assert 'FID_INPUT_HOUR_1: DOMESTIC_CHART_GRANULARITY' in data
    assert 'FID_PERIOD_DIV_CODE: period' in data


def test_m2_mobile_builder_and_watchbot_keep_existing_domain_controllers():
    frontend = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
    )
    conditions = (
        frontend
        / "components"
        / "board"
        / "builder"
        / "editors"
        / "ConditionBuilder.tsx"
    ).read_text(encoding="utf-8")
    workspace = (
        frontend
        / "components"
        / "board"
        / "watch-bot"
        / "WatchBotWorkspacePage.tsx"
    ).read_text(encoding="utf-8")
    job = (
        frontend
        / "components"
        / "board"
        / "watch-bot"
        / "WatchBotJobPage.tsx"
    ).read_text(encoding="utf-8")
    stock = (
        frontend
        / "components"
        / "board"
        / "watch-bot"
        / "WatchBotStockPage.tsx"
    ).read_text(encoding="utf-8")
    controller = (
        frontend
        / "components"
        / "board"
        / "watch-bot"
        / "useWatchBotWorkspaceController.ts"
    ).read_text(encoding="utf-8")
    css = (frontend / "app" / "globals.css").read_text(encoding="utf-8")

    assert "handleMoveCondition" in conditions
    assert "onReorderConditions(newConditions)" in conditions
    assert conditions.count("ds-builder-mobile-order") >= 2
    assert "조건 ${index + 1} 위로 이동" in conditions
    assert "캔들스틱 조건 ${index + 1} 위로 이동" in conditions
    assert "useViewportMode" in workspace
    assert "useViewportMode" in job
    assert "DsConfirmSheet" in workspace
    assert "DsConfirmSheet" in job
    assert "window.confirm(request.description)" in workspace
    assert "window.confirm(request.description)" in job
    assert "ds-watchbot-inline-confirm" in workspace
    assert "ds-watchbot-inline-confirm" in job
    assert "ds-watchbot-card-table" in workspace
    assert "ds-watchbot-card-table" in job
    assert "ds-watchbot-event-card-table" in job
    assert "ds-watchbot-event-card-table" in stock
    assert "useViewportMode" in stock
    assert "useViewportMode" not in controller
    assert "ds-builder-mobile-order button" in css
    assert "ds-watchbot-live-confirm" in css
    assert "ds-watchbot-card-table thead" in css


def test_m3_mobile_satellites_and_indices_share_responsive_contracts():
    open_api = ROOT / "apps" / "open-trading-api"
    frontend = open_api / "strategy_builder" / "frontend" / "src"

    resizable = (
        frontend
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "DeskResizable.tsx"
    ).read_text(encoding="utf-8")
    assert "maxHeight?: number | string" in resizable
    assert "contentMinimum?: boolean" in resizable
    assert "appliedResizableHeight(preferredHeight, measuredMinimum)" in resizable
    assert "maxHeight: contentMinimum ? undefined : maxHeight" in resizable
    assert "localStorage.setItem(STORE_PREFIX + key" in resizable

    for route, marker in (
        ("investor-aggregates", "investor-0440-mobile-cards"),
        ("agents", "agents-runs-mobile-cards"),
    ):
        source = (frontend / "app" / "markets" / route / "page.tsx").read_text(
            encoding="utf-8"
        )
        assert 'viewportMode === "mobile"' in source
        assert '"60dvh"' in source
        assert marker in source
        assert "MobileDataCard" in source

    indices = (
        frontend
        / "components"
        / "board"
        / "indices"
        / "IndicesWorkbenchPage.tsx"
    ).read_text(encoding="utf-8")
    workspace_css = (frontend / "app" / "globals.css").read_text(encoding="utf-8")
    assert 'classList.add("ds-indices-expanded-open")' in indices
    assert 'aria-controls="indices-secondary-tools"' in indices
    assert 'className="ds-row ds-indices-toolbar"' in indices
    assert ".ds-indices-toolbar { width: 100%; min-width: 0; }" in workspace_css
    assert ".ds-indices-chart-shell.is-expanded" in workspace_css
    assert "z-index: 140" in workspace_css

    frontend_root = open_api / "strategy_builder" / "frontend"
    assert not (frontend_root / "eslint_output.json").exists()
    assert not (frontend_root / "src" / "app" / "builder" / "wiki").exists()
    assert not (frontend_root / "src" / "app" / "markets" / "[market]").exists()

    shared_css = (open_api / "frontend-shared" / "src" / "design" / "primitives.css").read_text(
        encoding="utf-8"
    )
    shared_breakpoints = {
        int(value)
        for value in re.findall(r"@media \(max-width: (\d+)px\)", shared_css)
    }
    assert shared_breakpoints == {600, 900}
    assert ".ds-m-nav" in shared_css
    assert ".ds-m-nav-item" in shared_css
    assert ".ds-m-sheet-layer" in shared_css
    assert ".ds-m-sheet-backdrop" in shared_css
    assert ".ds-m-sheet" in shared_css
    assert ".ds-m-cta" in shared_css
    assert "min-height: var(--ds-mobile-nav-h)" in shared_css
    assert "min-height: var(--ds-mobile-cta-h)" in shared_css

    mobile_sources = "\n".join(
        path.read_text(encoding="utf-8")
        for path in (
            frontend / "components" / "ui" / "DsConfirmSheet.tsx",
            frontend
            / "components"
            / "markets"
            / "shared"
            / "desk"
            / "mobile"
            / "DeskMobileTabs.tsx",
            frontend
            / "components"
            / "markets"
            / "shared"
            / "desk"
            / "mobile"
            / "DeskMobileTicketSheet.tsx",
            frontend
            / "components"
            / "markets"
            / "shared"
            / "desk"
            / "mobile"
            / "DeskMobileSymbol.tsx",
        )
    )
    for class_name in (
        "ds-m-sheet-layer",
        "ds-m-sheet-backdrop",
        "ds-m-sheet",
        "ds-m-cta",
    ):
        assert class_name in mobile_sources
    assert "ds-desk-watchlist" not in workspace_css
    assert "calc(82px + env(safe-area-inset-bottom))" not in workspace_css
    assert "calc(88px + env(safe-area-inset-bottom))" not in workspace_css


def test_m4_workspace_pwa_candle_budget_and_measurement_contracts():
    open_api = ROOT / "apps" / "open-trading-api"
    frontend_root = open_api / "strategy_builder" / "frontend"
    frontend = frontend_root / "src"

    layout = (frontend / "app" / "layout.tsx").read_text(encoding="utf-8")
    manifest = (frontend_root / "public" / "manifest.webmanifest").read_text(
        encoding="utf-8"
    )
    assert 'APP_FLAVOR === "workspace"' in layout
    assert "NEXT_PUBLIC_BASE_PATH" in layout
    assert 'manifest: publicAsset("/manifest.webmanifest")' in layout
    assert 'publicAsset("/apple-touch-icon.png")' in layout
    assert '"start_url": "./markets"' in manifest
    assert '"display": "standalone"' in manifest
    for icon in ("icon-192.png", "icon-512.png", "apple-touch-icon.png"):
        assert (frontend_root / "public" / icon).is_file()
    icon_source = (frontend_root / "public" / "icon-source.svg").read_text(
        encoding="utf-8"
    )
    assert "MyTradingDesk MTD monogram" in icon_source
    assert "serviceWorker.register" not in "\n".join(
        path.read_text(encoding="utf-8", errors="ignore")
        for path in frontend.rglob("*")
        if path.is_file()
    )

    desk_page = (
        frontend / "components" / "markets" / "shared" / "desk" / "DeskPage.tsx"
    ).read_text(encoding="utf-8")
    live_hook = (
        frontend
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "useDeskLiveData.ts"
    ).read_text(encoding="utf-8")
    kr_adapter = (
        frontend / "components" / "markets" / "shared" / "desk" / "live" / "kr.ts"
    ).read_text(encoding="utf-8")
    us_adapter = (
        frontend / "components" / "markets" / "shared" / "desk" / "live" / "us.ts"
    ).read_text(encoding="utf-8")
    us_adapter_test = (
        frontend
        / "components"
        / "markets"
        / "shared"
        / "desk"
        / "live"
        / "us.test.ts"
    ).read_text(encoding="utf-8")
    market_api = (frontend / "lib" / "api" / "market.ts").read_text(encoding="utf-8")
    assert "viewportMode," in desk_page
    assert "MOBILE_MINUTE_CANDLE_LIMIT = 3_000" in live_hook
    assert "MINUTE_CANDLES_DEEP_LIMIT" in live_hook
    assert "candleLimitRef" in live_hook
    assert "viewportModeRef" in live_hook
    assert "ctx.candleLimit" in kr_adapter
    assert "ctx.candleLimit" in us_adapter
    assert 'url.includes("limit=3000")' in us_adapter_test
    assert 'url.includes("limit=20000")' in us_adapter_test
    assert "DAILY_CANDLES_DEEP_LIMIT = 20_000" in market_api
    assert "limit = DAILY_CANDLES_DEEP_LIMIT" in market_api

    measure = (ROOT / "scripts" / "desk-realtime-measure.mjs").read_text(
        encoding="utf-8"
    )
    for contract in (
        "--mobile",
        "--cpu-throttle",
        "Emulation.setCPUThrottlingRate",
        "width: 412, height: 839",
        "pageErrorsAbsent",
        "observedRenderAtMost5PerSecond",
        "symbolSwitchChartRedisplayAtMost3Seconds",
        "data-desk-chart-code",
        "minuteOfDay < 920",
        "desk-realtime-measure-${clock.dateKey}.json",
    ):
        assert contract in measure

    chart_panel = (
        frontend / "components" / "markets" / "shared" / "desk" / "DeskChartPanel.tsx"
    ).read_text(encoding="utf-8")
    assert "data-desk-chart-code={instrument.code}" in chart_panel

    for retired in (
        "MobileBottomSheet.tsx",
        "MobileSegmentedTabs.tsx",
        "MobileKeyValueGrid.tsx",
    ):
        assert not (frontend / "components" / "ui" / retired).exists()
