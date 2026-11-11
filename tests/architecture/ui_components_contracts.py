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

from .conftest import normalize_source, code_without_comments, parse_entries

ROOT = Path(__file__).resolve().parents[2]


def extract_ts_functions(source_path: Path | str, *, jsx: bool = False, templates: bool = False):
    """Read function bodies, JSX props, or template text/expressions with TypeScript."""
    script = ROOT / "tests/architecture/ts_ast_extract.mjs"
    from_stdin = jsx or templates
    try:
        result = subprocess.run(
            ["node", str(script), "--templates" if templates else "--jsx" if jsx else str(source_path)],
            input=str(source_path) if from_stdin else None,
            capture_output=True,
            text=True,
            check=False,
        )
    except FileNotFoundError as error:
        raise AssertionError("Node.js is required for the TypeScript AST contract") from error
    assert result.returncode == 0, f"TypeScript AST extraction failed: {result.stderr}"
    parsed = json.loads(result.stdout)
    return parsed if from_stdin else parsed["functions"]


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


def css_declarations(source: str, selector: str) -> dict[str, str]:
    """Compare selectors with whitespace folding only; consume every declaration."""
    rules = [body for head, body in re.findall(r"([^{}]+)\{([^{}]*)\}", code_without_comments(source))
             if " ".join(head.split()) == " ".join(selector.split())]
    assert len(rules) == 1, f"expected one CSS rule: {selector}"
    entries = parse_entries(rules[0], r"\s*([\w-]+)\s*:\s*([^;{}]+?)\s*(?:;\s*|$)")
    declarations = dict(entries)
    assert len(entries) == len(declarations), "duplicate CSS declaration"
    return declarations


def test_source_normalization_preserves_literal_values_and_token_boundaries():
    assert normalize_source('limit = 3_000; call("label with space", limit)') == normalize_source(
        'limit=3000;\ncall( "label with space" , limit )'
    )
    assert normalize_source('"label with space"') != normalize_source('"labelwithspace"')
    assert normalize_source("first second") != normalize_source("firstsecond")
    assert normalize_source("page < limit") != normalize_source("page <= limit")
    assert normalize_source("'x'") != normalize_source('"x"')
    assert normalize_source("mode = 0640") != normalize_source("mode = 640")
    assert normalize_source("call()") not in normalize_source("/* call() */ other()")
    assert normalize_source("return value", language="python") != normalize_source("return\nvalue", language="python")
    assert normalize_source("if ready:\n    send()\n    done()", language="python") != normalize_source(
        "if ready:\n    send()\ndone()", language="python"
    )
    assert normalize_source("if ready:\n    send()", language="python") == normalize_source(
        "if ready: # comment\n  send( )", language="python"
    )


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

    assert normalize_source('"기관계 순수량", "현재가", "전일대비", "등락률", "거래량"', language="ts") in normalize_source(desk_page, language="ts")
    assert "{s0441.note}" in desk_page
    assert normalize_source('"absolute_values_unsupported_reason": "gross_buy_sell_not_in_official_response"') in normalize_source(desk_handler)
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
    assert normalize_source('return "1001"') in normalize_source(desk_handler)
    # 자동 KIS 호출은 full six-field query builder와 exact query allowlist를 함께 쓴다.
    assert normalize_source('investorAggregateKISQuery(scope, metric, direction, "0")') in normalize_source(desk_handler)
    assert normalize_source('validKISInvestorQuery(kisInvestorAggregatePath') in normalize_source(desk_handler)


def test_investor_trade_by_stock_daily_proxy_keeps_documented_blank_params_optional():
    generated_quote = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "api-gateway-go"
        / "handlers"
        / "generated_domestic_stock_quote.go"
    ).read_text(encoding="utf-8")

    assert normalize_source('g.Get("/investor-trade-by-stock-daily"') in normalize_source(generated_quote)
    assert normalize_source('AnyQueryParam("", "FID_ORG_ADJ_PRC", "fid_org_adj_prc")') in normalize_source(generated_quote)
    assert normalize_source('AnyQueryParam("", "FID_ETC_CLS_CODE", "fid_etc_cls_code")') in normalize_source(generated_quote)


def test_investor_time_trend_is_kis_0403_only_without_ls_paths():
    """시장 전체 시간대별 투자자 추이 계약(U20, 사용자 10/22 결정 4) — 원천은
    게이트웨이 한투 0403 기록기(60s 캐시) 하나다. LS t1602 조회 경로(코어
    /api/ls/investor-time-trend)와 LS BMT/UBT/NBT 실시간 경로(피드 investor.go,
    게이트웨이 /realtime/investor·investor-stream)는 제거됐다. 데스크는 KRX 축만
    곡선(DeskSeriesChart)과 누적 스냅샷 바로 그린다."""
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

    feed = ROOT / "apps" / "open-trading-api" / "ls-market-feed"
    market_redis = (
        ROOT / "apps" / "open-trading-api" / "api-gateway-go" / "handlers" / "market_redis.go"
    ).read_text(encoding="utf-8")

    # 코어엔진: LS t1602 조회 경로 없음.
    assert '"t1602InBlock"' not in ls_rest
    assert "fetch_investor_time_trend" not in ls_rest
    assert "ls_investor_time_trend" not in ls_api
    assert "/api/ls/investor-time-trend" not in core_main
    # 피드·게이트웨이: LS 실시간 투자자·장운영 경로 없음.
    assert not (feed / "investor.go").exists()
    assert not (feed / "marketstatus.go").exists()
    assert "/investor-stream" not in market_redis
    # 게이트웨이: 60s 캐시 뒤 한투 0403 기록기만, LS 폴백 없음.
    assert normalize_source('investorTimeTrendCacheTTL = 60 * time.Second') in normalize_source(gateway_handler)
    assert "/api/ls/" not in gateway_handler
    assert "d.InvestorKIS.Snapshot" in gateway_handler
    assert normalize_source('g.Get("/investor-time-trend", marketInvestorTimeTrend(d))') in normalize_source(gateway_trends)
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
    assert normalize_source('session !== "J" && session !== "NX" && session !== "UN"', language="ts") in normalize_source(live, language="ts")
    assert normalize_source('return [session];', language="ts") in normalize_source(live, language="ts")
    assert "sessionFallbackMarkets" not in live
    assert normalize_source('if (feedMode === "krx") return "J";', language="ts") in normalize_source(live, language="ts")
    assert normalize_source('if (feedMode === "nxt") return "NX";', language="ts") in normalize_source(live, language="ts")
    assert normalize_source('if (feedMode === "unified") return "UN";', language="ts") in normalize_source(live, language="ts")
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

    assert normalize_source('const key = `${code}|${session}`;', language="ts") in normalize_source(live, language="ts")
    assert "priceCache.get(key)" in live
    assert normalize_source('const streamContextKey = `${exchange ?? ""}:${selectedCode}:${session}`;', language="ts") in normalize_source(hook, language="ts")
    assert normalize_source('streamContextRef.current = streamContextKey', language="ts") in normalize_source(hook, language="ts")
    assert "세션 탭 전환" in hook
    # US display curves survive authority/session transitions; domestic state still resets.
    assert normalize_source('setLiveState(prev => market === "us" ? { ...EMPTY_LIVE_STATE, sparkByCode: prev.sparkByCode, sparkTimesByCode: prev.sparkTimesByCode } : EMPTY_LIVE_STATE)', language="ts") in normalize_source(hook, language="ts")
    assert normalize_source('sparkStore.clear()', language="ts") in normalize_source(hook, language="ts")
    assert normalize_source('setOverlay(prev => resetDomainsForSessionChange(prev, status, rules).overlay)', language="ts") in normalize_source(hook, language="ts")
    assert normalize_source('setStatus(prev => resetDomainsForSessionChange(overlay, prev, rules).status)', language="ts") in normalize_source(hook, language="ts")
    assert normalize_source('const nextOverlay = resetOverlayForSessionChange(overlay, rules)', language="ts") in normalize_source(session_overlay, language="ts")
    assert normalize_source('if (!rules.sessionDomains.includes(domain)) continue;', language="ts") in normalize_source(session_overlay, language="ts")
    assert normalize_source('for (const field of SESSION_DOMAIN_FIELDS[domain]) delete nextOverlay[field];', language="ts") in normalize_source(session_overlay, language="ts")
    assert normalize_source('nextStatus[domain] = { origin: "sample" };', language="ts") in normalize_source(session_overlay, language="ts")
    assert normalize_source('return rules.resetOverlayOnSessionChange(prev)', language="ts") in normalize_source(session_overlay, language="ts")
    assert normalize_source('resetOverlayOnSessionChange: resetKrOverlay', language="ts") in normalize_source(rules, language="ts")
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

    assert normalize_source('const HIDDEN_VISIBILITY_STATE: DocumentVisibilityState = "hidden"', language="ts") in normalize_source(hook, language="ts")
    assert "useSyncExternalStore(" in hook
    assert normalize_source('let skippedHidden = false', language="ts") in normalize_source(hook, language="ts")
    assert "void run(true)" in hook
    assert normalize_source('document.addEventListener("visibilitychange", onVisibility)', language="ts") in normalize_source(hook, language="ts")
    assert normalize_source('document.removeEventListener("visibilitychange", onVisibility)', language="ts") in normalize_source(hook, language="ts")
    assert normalize_source('const streamReady = ready && pageVisible', language="ts") in normalize_source(hook, language="ts")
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
    assert normalize_source('useQuoteOnlyStream({', language="ts") in normalize_source(hook, language="ts")
    assert "enabled: streamReady" in hook
    assert normalize_source('const close = openStream(', language="ts") in normalize_source(quote_hook, language="ts")
    assert normalize_source('return () => {', language="ts") in normalize_source(quote_hook, language="ts")
    assert "close();" in quote_hook
    assert normalize_source('document.addEventListener("visibilitychange"', language="ts") in normalize_source(quote_hook, language="ts")
    assert "!pageVisible" in quote_hook
    for stream in (
        "adapter.openOrderbookStream(",
        "adapter.openTapeStream(",
        "adapter.openFlowStream(",
        "adapter.openNoticeStream(",
    ):
        assert stream in hook
    assert hook.count("if (!streamReady") >= 5
    assert normalize_source('quoteStreamAlive: pageVisible && streamAlive.quote', language="ts") in normalize_source(hook, language="ts")
    assert normalize_source('bookStreamAlive: pageVisible && streamAlive.book', language="ts") in normalize_source(hook, language="ts")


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
    assert normalize_source('strokeWidth = 1.75', language="ts") in normalize_source(source, language="ts")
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
    assert normalize_source('if (onNavigate) onNavigate(navigate)', language="ts") in normalize_source(nav, language="ts")
    assert "window.location.assign(href)" in nav
    assert normalize_source('onNavigate?: (navigate: () => void) => void', language="ts") in normalize_source(nav, language="ts")
    assert normalize_source('symbolScreen.open ? symbolScreen.replaceSheetForNavigation : undefined', language="ts") in normalize_source(shell, language="ts")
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
    assert normalize_source('const controller = useDeskController', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('keyboardShortcuts: viewportMode === "desktop"', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('<DeskMobileShell', language="ts") in normalize_source(page, language="ts")
    assert normalize_source('<DeskLayout', language="ts") in normalize_source(page, language="ts")
    assert page.count("<DeskSettingsModal") == 1
    assert normalize_source('tabs={tabsFor(P.hasFlow, "mobile")}', language="ts") in normalize_source(page, language="ts")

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
    assert normalize_source('if (props.disabled) return <>{props.children}</>', language="ts") in normalize_source(resizable, language="ts")
    assert normalize_source('disabled={!resizable}', language="ts") in normalize_source(feature_panels, language="ts")
    assert financials.count("disabled={!resizable}") == 2
    assert flow.count("disabled={!resizable}") == 2
    assert css_declarations(css, ".ds-desk-mobile-info .ds-table-tall")
    assert "overflow-x: auto" in css
    declarations = css_declarations(css, '.ds-desk-mobile-info .ds-table-tall > .ds-table')
    assert {'min-width': '720px'}.items() <= declarations.items()
    declarations = css_declarations(css, '.ds-mobile-menu-head > .ds-icon-btn')
    assert {'width': '44px', 'height': '44px'}.items() <= declarations.items()
    declarations = css_declarations(css, '.ds-desk-mobile-symbol-title-row > .ds-badge')
    assert {'min-height': '44px'}.items() <= declarations.items()
    assert "D7의 유일한 32px 예외" in css
    assert any(
        element["tag"] == "nav" and not element["spreads"]
        and element["attributes"].get("className") == {"kind": "string", "text": "ds-mobile-market-switch"}
        and element["attributes"].get("aria-label") == {"kind": "string", "text": "시장 선택"}
        for element in extract_ts_functions(home, jsx=True)
    )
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
    assert "종목 목록 갱신" in settings
    assert "시세 연결을 관리합니다" in settings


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
    assert normalize_source('controller={orderController}', language="ts") in normalize_source(desk_page, language="ts")
    assert normalize_source('executeOrder(request, mutationOptions)', language="ts") in normalize_source(shared_trade_panel, language="ts")
    assert "주문 점검 (전송 안 함)" in shared_trade_panel
    assert "실전 주문 동의" in shared_trade_panel
    assert '"X-Confirm-Live": "yes"' in shared_trade_panel
    assert "postDaytimeOrder(" in shared_trade_panel
    assert "postOrderResv(" in shared_trade_panel
    assert normalize_source('currentCapability.value.reservation', language="ts") in normalize_source(shared_trade_panel, language="ts")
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

    assert any(element["tag"] == "DeskPage" and not element["spreads"]
               and element["attributes"].get("market") == {"kind": "string", "text": "kr"}
               for element in extract_ts_functions(domestic_page, jsx=True))
    assert any(element["tag"] == "DeskPage" and not element["spreads"]
               and element["attributes"].get("market") == {"kind": "string", "text": "us"}
               for element in extract_ts_functions(overseas_page, jsx=True))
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
    assert any(template["head"] == 'md:obtick:' and len(template["spans"]) == 1
               and normalize_source(template["spans"][0]["expression"], language="ts") == normalize_source('code', language="ts")
               and template["spans"][0]["literal"] == ''
               for template in extract_ts_functions(measure_script, templates=True))
    assert "currentPriceAtLeast80PctOfServerTransitions" in measure_script
    assert "bestLevelAtLeast100Changes" in measure_script
    assert normalize_source('export const viewport: Viewport', language="ts") in normalize_source(layout, language="ts")
    assert 'viewportFit: "cover"' in layout
    assert "color: VIEWPORT_THEME_COLORS.light" in layout
    assert "color: VIEWPORT_THEME_COLORS.dark" in layout
    for chart in (desk_chart, watch_bot_chart):
        assert "horzTouchDrag: true" in chart
        assert "vertTouchDrag: false" in chart
        assert "pinch: true" in chart
        assert normalize_source('trackingMode: { exitMode: 1', language="ts") in normalize_source(chart, language="ts")
    assert normalize_source('className="ds-data-xs ds-desk-chart-readout"', language="ts") in normalize_source(desk_chart, language="ts")
    assert ".ds-desk-chart-readout" in globals_css
    assert "transform: translateX(-50%)" in globals_css
    assert normalize_source('useSyncExternalStore(subscribe, getViewportSnapshot, getViewportServerSnapshot)', language="ts") in normalize_source(viewport_hook, language="ts")
    assert normalize_source('return "desktop"', language="ts") in normalize_source(viewport_hook, language="ts")
    assert 'viewportMode === "mobile"' in desk_page
    assert normalize_source('<DeskMobileShell', language="ts") in normalize_source(desk_page, language="ts")
    assert normalize_source('<DeskLayout', language="ts") in normalize_source(desk_page, language="ts")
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

    assert normalize_source('digits.length > 6', language="ts") in normalize_source(helper, language="ts")
    assert "digits.slice(-6)" not in helper
    assert normalize_source('normalizeDomesticStockCode(ctx.code)', language="ts") in normalize_source(orderbook_adapter, language="ts")
    assert normalize_source('normalizeDomesticStockCodeWithPrefix(item.code)', language="ts") in normalize_source(watchlist_preview_model, language="ts")
    assert normalize_source('code: candidate.key', language="ts") in normalize_source(watchlist_preview_model, language="ts")
    assert 'if (!candidate.key)' in watchlist_preview_model


def test_watchlists_and_symbol_search_stay_volume_backed_and_bootstrap_catalog():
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

    assert "ensureSymbolCatalogReady" in symbols_api
    assert normalize_source('collectMasterFiles()', language="ts") in normalize_source(symbols_api, language="ts")
    assert normalize_source('return fetchSymbolSearch(query, limit, exchange).catch(() => firstPass);', language="ts") in normalize_source(symbols_api, language="ts")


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
    assert normalize_source('RegisterWorkspaceState(api.Group("/workspace"), deps)') in normalize_source(gateway_main)
    assert "/strategy-builder/custom-strategies" in workspace_handler
    assert "/strategy-builder/execute-stocks" in workspace_handler
    assert "/backtester/stocks" not in workspace_handler
    assert "strategy-builder/custom-strategies" in workspace_handler
    assert "strategy-builder/execute-stocks" in workspace_handler
    assert "listBuilderCustomStrategies" in builder_storage
    assert "mutateBuilderCustomStrategy" in builder_storage
    assert normalize_source('const current = await loadConfirmedStrategies();', language="ts") in normalize_source(builder_storage, language="ts")
    assert normalize_source('mutateBuilderCustomStrategy({ strategy, ...(previous ? { expected: previous } : {}) })', language="ts") in normalize_source(builder_storage, language="ts")
    workspace_api = (
        ROOT / "apps/open-trading-api/strategy_builder/frontend/src/lib/api/workspace-state.ts"
    ).read_text(encoding="utf-8")
    assert normalize_source('apiPost<WorkspaceEnvelope<BuilderCustomStrategiesPayload>>("/api/workspace/strategy-builder/custom-strategies/import", mutation,)', language="ts") in normalize_source(workspace_api, language="ts")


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
    assert normalize_source('data-market={def.region === "overseas" ? "us" : "kr"}', language="ts") in normalize_source(board, language="ts")
    assert normalize_source('market={activeMarket}', language="ts") in normalize_source(board, language="ts")
    assert normalize_source('directionColors("dark", market)', language="ts") in normalize_source(chart, language="ts")
    assert normalize_source('FID_INPUT_HOUR_1: DOMESTIC_CHART_GRANULARITY', language="ts") in normalize_source(data, language="ts")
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
    importer = (
        frontend
        / "components"
        / "board"
        / "builder"
        / "StrategyImportPage.tsx"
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

    assert "StrategyImportPage" in (frontend / "app/builder/page.tsx").read_text(encoding="utf-8")
    assert 'type="file" accept=".yaml,.yml"' in importer
    assert 'aria-label="YAML 붙여넣기"' in importer
    assert 'aria-label="가져온 전략 목록"' in importer
    assert normalize_source('parseYamlToBuilderState(source)', language="ts") in normalize_source(importer, language="ts")
    assert normalize_source('await saveStrategy(checked.state, replacement || undefined)', language="ts") in normalize_source(importer, language="ts")
    assert not (frontend / "components/board/builder/editors/ConditionBuilder.tsx").exists()
    assert "onReorderConditions" not in importer
    assert "useViewportMode" in workspace
    assert "useViewportMode" in job
    assert "DsConfirmSheet" in workspace
    assert "DsConfirmSheet" in job
    for page in (workspace, job):
        assert '<Dialog title={confirmation.title}' in page
        assert 'onClick={acceptConfirmation}' in page
        assert 'open={viewportMode === "mobile" && confirmationSheet.open' in page
        request = page.split('const requestConfirmation =', 1)[1].split('\n  };', 1)[0]
        assert 'setConfirmation(request)' in request
        assert 'confirmationSheet.openSheet()' in request
        assert not re.search(r'\b(?:action|acceptConfirmation)\s*\(', request)
        assert 'window.confirm' not in request
        accept = page.split('const acceptConfirmation =', 1)[1].split('\n  };', 1)[0]
        assert 'const action = confirmation?.action' in accept
        assert 'setConfirmation(null)' in accept
        assert 'confirmationSheet.closeSheet()' in accept
        assert 'action?.()' in accept
    assert "ds-watchbot-inline-confirm" in workspace
    assert "ds-watchbot-inline-confirm" in job
    assert "ds-watchbot-card-table" in workspace
    assert "ds-watchbot-card-table" in job
    assert "ds-watchbot-event-card-table" in job
    assert "ds-watchbot-event-card-table" in stock
    assert "useViewportMode" in stock
    assert "useViewportMode" not in controller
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
    assert normalize_source('appliedResizableHeight(preferredHeight, measuredMinimum)', language="ts") in normalize_source(resizable, language="ts")
    assert normalize_source('maxHeight: contentMinimum ? undefined : maxHeight', language="ts") in normalize_source(resizable, language="ts")
    assert normalize_source('localStorage.setItem(STORE_PREFIX + key', language="ts") in normalize_source(resizable, language="ts")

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
    assert normalize_source('classList.add("ds-indices-expanded-open")', language="ts") in normalize_source(indices, language="ts")
    assert normalize_source('aria-controls="indices-secondary-tools"', language="ts") in normalize_source(indices, language="ts")
    assert normalize_source('className="ds-row ds-indices-toolbar"', language="ts") in normalize_source(indices, language="ts")
    declarations = css_declarations(workspace_css, '.ds-indices-toolbar')
    assert {'width': '100%', 'min-width': '0'}.items() <= declarations.items()
    assert ".ds-indices-chart-shell.is-expanded" in workspace_css
    assert re.search(r"(?m)^[ \t]*z-index\s*:\s*140\s*;", code_without_comments(workspace_css))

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
    assert normalize_source('manifest: publicAsset("/manifest.webmanifest")', language="ts") in normalize_source(layout, language="ts")
    assert normalize_source('publicAsset("/apple-touch-icon.png")', language="ts") in normalize_source(layout, language="ts")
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
    # B2: viewport changes layout only; both devices use the canonical request.
    assert 'MOBILE_MINUTE_CANDLE_LIMIT' not in live_hook
    assert "MINUTE_CANDLES_DEEP_LIMIT" in live_hook
    assert normalize_source("limit: MINUTE_CANDLES_DEEP_LIMIT", language="ts") in normalize_source(live_hook, language="ts")
    assert "viewportMode" not in live_hook
    assert "ctx.candleLimit" in kr_adapter
    assert "ctx.candleLimit" in us_adapter
    assert normalize_source('url.includes("limit=3000")', language="ts") in normalize_source(us_adapter_test, language="ts")
    assert normalize_source('url.includes("limit=20000")', language="ts") in normalize_source(us_adapter_test, language="ts")
    assert normalize_source('DAILY_CANDLES_DEEP_LIMIT = 20_000', language="ts") in normalize_source(market_api, language="ts")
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
    assert normalize_source('data-desk-chart-code={instrument.code}', language="ts") in normalize_source(chart_panel, language="ts")

    for retired in (
        "MobileBottomSheet.tsx",
        "MobileSegmentedTabs.tsx",
        "MobileKeyValueGrid.tsx",
    ):
        assert not (frontend / "components" / "ui" / retired).exists()
