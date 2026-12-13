# 결론: 자동 KIS transport는 exact investor surface, private candle ingestion,
# N1 달력 증거 수집, U2 portfolio_read와 SPLIT P3의 exact 조회 소유자만 허용한다.
# 기각: origin 이름이나 market 파일 패턴만으로 허용 범위를 넓히지 않는다.
# V1c 결론: 국내지수 호환 경로의 candle-store 근거는 의미 문자열로 검사한다.
# gofmt 열 맞춤 공백은 동작을 설명하지 못하므로 계약 증거로 삼는 안을 기각했다.
from __future__ import annotations

from pathlib import Path
import ast
import re


from .conftest import normalize_source, code_without_comments, parse_entries

ROOT = Path(__file__).resolve().parents[2]


def _read(relative: str) -> str:
    return (ROOT / relative).read_text(encoding="utf-8")


def test_execution_provider_missing_is_fail_closed_at_gateway_and_watch_bot() -> None:
    gateway_context = _read(
        "apps/open-trading-api/api-gateway-go/handlers/execution_context.go"
    )
    gateway_registry = _read("apps/open-trading-api/api-gateway-go/handlers/broker.go")
    gateway_main = _read("apps/open-trading-api/api-gateway-go/main.go")
    rust_api = _read("apps/open-trading-api/core-engine-rust/src/watch_bot/api.rs")
    rust_model = _read("apps/open-trading-api/core-engine-rust/src/watch_bot/model.rs")

    assert normalize_source('case "kis":') in normalize_source(gateway_context)
    assert normalize_source('return ""') in normalize_source(gateway_context)
    assert "DefaultExecutionBroker()" not in gateway_context
    assert normalize_source('return unavailableBroker{provider: provider}') in normalize_source(gateway_registry)
    assert gateway_main.count("handlers.RequireExecutionProvider(deps)") >= 10
    assert normalize_source('"kis" => "kis".to_string()', language="rust") in normalize_source(rust_api, language="rust")
    assert normalize_source('_ => String::new()', language="rust") in normalize_source(rust_api, language="rust")
    assert normalize_source('pub(super) fn default_execution_provider() -> String {\n    String::new()', language="rust") in normalize_source(rust_model, language="rust")


def test_kis_outbound_metrics_include_origin_and_auth_tokenp() -> None:
    gateway_metrics = _read("apps/open-trading-api/api-gateway-go/kis/metrics.go")
    gateway_auth = _read("apps/open-trading-api/api-gateway-go/auth/auth.go")
    gateway_main = _read("apps/open-trading-api/api-gateway-go/main.go")
    gateway_client = _read("apps/open-trading-api/api-gateway-go/kis/client.go")
    core_metrics = _read("apps/open-trading-api/core-engine-rust/src/observability.rs")
    core_auth = _read("apps/open-trading-api/core-engine-rust/src/kis_auth.rs")

    assert 'origin=%q' in gateway_metrics
    assert 'Path: "/oauth2/tokenP"' in gateway_auth
    assert 'TRID: "oauth2/tokenP"' in gateway_auth
    assert '"oauth2/tokenP",' in core_auth
    assert normalize_source('SetOutboundObserver(kisClient.ObserveAuthOutbound)') in normalize_source(gateway_main)
    # 사용자 2026-09-01 예외: 투자자 수급 0403/0433/0416만 method+path+TR
    # 정확 일치로 자동 허용한다. origin 문자열만으로는 절대 통과하지 않는다.
    assert normalize_source('allowedAutomaticMarketData(method, path, trID)') in normalize_source(gateway_client)
    assert normalize_source('origin != "market_data" || !allowedAutomaticMarketData') in normalize_source(gateway_client)
    automatic_allowlist = gateway_client.split(
        "func allowedAutomaticMarketData", 1
    )[1].split("// Call invokes", 1)[0]
    assert "HHDFC55010000" not in automatic_allowlist
    for tr_id in ("FHPTJ04030000", "FHKST644400C0", "HHPTJ04160200"):
        assert gateway_client.count(tr_id) == 1
    assert normalize_source('origin != "portfolio_read" || !allowedPortfolioRead(method, path, trID)') in normalize_source(gateway_client)
    portfolio_allowlist = gateway_client.split("func allowedPortfolioRead", 1)[1].split(
        "// Call invokes", 1
    )[0]
    for method_path_tr in (
        ("/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R"),
        ("/uapi/overseas-stock/v1/trading/inquire-balance", "TTTS3012R"),
        ("/uapi/overseas-stock/v1/trading/inquire-present-balance", "CTRP6504R"),
    ):
        assert all(value in portfolio_allowlist for value in method_path_tr)
    assert 'origin=\\"{}\\"' in core_metrics
    assert normalize_source('pub async fn token(&self, mode: Mode, origin: &str)', language="rust") in normalize_source(core_auth, language="rust")


def test_context_source_maintenance_tracks_all_builds_and_sec_sent_vs_skipped() -> None:
    maintenance = _read("apps/context-service/service/source_maintenance.py")
    provider_common = _read("apps/context-service/service/providers/common.py")
    context_app = _read("apps/context-service/service/app.py")
    scheduler = _read("apps/context-service/service/scheduler.py")
    sec = _read("apps/context-service/service/providers/adapters/us_sec.py")
    shared_builder = _read("apps/context-service/service/providers/bundle_builder.py")

    assert "self._active[build_id]" in maintenance
    assert "ContextVar[BuildContext | None]" in maintenance
    assert "self._local = threading.local()" not in maintenance
    assert normalize_source('copy_context().run', language="python") in normalize_source(provider_common, language="python")
    assert "probe_build_started" in maintenance
    assert "drain timed out" in maintenance
    assert normalize_source('@app.exception_handler(SourceMaintenanceBlocked)', language="python") in normalize_source(context_app, language="python")
    assert normalize_source('source_maintenance.build(build_origin, maintenance_token)', language="python") in normalize_source(context_app, language="python")
    expected_origin = ast.parse('f"worker:scheduled-refresh:{scope}"', mode="eval").body
    assert any(isinstance(node, ast.keyword) and node.arg == "build_origin"
               and ast.dump(node.value) == ast.dump(expected_origin)
               for node in ast.walk(ast.parse(context_app)))
    expected_route = ast.parse('f"route:bundle:{_normalize_scope(scope)}:consumer="', mode="eval").body
    assert any(isinstance(node, ast.JoinedStr)
               and ast.dump(ast.JoinedStr(values=node.values[:len(expected_route.values)])) == ast.dump(expected_route)
               for node in ast.walk(ast.parse(context_app)))
    assert 'X-Source-Maintenance-Lease' not in context_app
    assert '"/api/ops/sec/recovery-probe"' in context_app
    assert "maintenance_token=lease_token" in context_app
    assert normalize_source('dispatch_allowed=source_maintenance.normal_build_allowed', language="python") in normalize_source(context_app, language="python")
    assert normalize_source('if not self._dispatch_allowed():', language="python") in normalize_source(scheduler, language="python")
    assert 'outcome="sent"' in sec
    assert 'outcome="skipped"' in sec
    assert '"last_sent_at_utc"' in sec
    assert "_schedule_full_bundle_warm" not in context_app
    assert normalize_source('if "financials" in included_groups', language="python") in normalize_source(shared_builder, language="python")
    for market in ("kr", "us"):
        adapter = _read(f"apps/context-service/service/providers/{market}_builder.py")
        assert any(isinstance(node, ast.Return) and isinstance(node.value, ast.Call)
                   and isinstance(node.value.func, ast.Name) and node.value.func.id == "build_context_bundle"
                   for node in ast.walk(ast.parse(adapter)))


def test_automatic_market_data_consumers_do_not_fall_back_to_kis() -> None:
    market = _read("apps/open-trading-api/api-gateway-go/handlers/market.go")
    batch = _read("apps/open-trading-api/api-gateway-go/handlers/market_batch.go")
    daily = _read("apps/open-trading-api/api-gateway-go/handlers/market_daily.go")
    trends = _read("apps/open-trading-api/api-gateway-go/handlers/market_trends.go")
    investor = _read(
        "apps/open-trading-api/api-gateway-go/handlers/market_investor_aggregates.go"
    )

    assert "kisFallback" not in market
    assert "d.KIS.Call(" not in market
    assert "fetchKISBatchPriceRows" not in batch
    assert "d.KIS.Call(" not in daily
    assert "HHDFS00000300" not in trends
    assert "r.deps.KIS.Call(" not in trends
    assert "former file also contained disabled KIS" in investor
    assert "d.KIS.Call(" not in investor


def test_broad_default_deny_gate_covers_new_automatic_market_data_files() -> None:
    """새 Go/Rust/Python 런타임 파일도 자동 KIS transport를 되살릴 수 없어야 한다."""

    handler_root = ROOT / "apps/open-trading-api/api-gateway-go/handlers"
    automatic_market_files = sorted(
        path
        for path in handler_root.glob("market*.go")
        if not path.name.endswith("_test.go")
    )
    assert automatic_market_files
    offenders = []
    for path in automatic_market_files:
        source = path.read_text(encoding="utf-8")
        if "d.KIS.Call(" in source or "r.deps.KIS.Call(" in source:
            offenders.append(path.relative_to(ROOT).as_posix())
    assert offenders == []

    # 배포되는 Go 전체 트리를 재귀로 훑는다. KIS transport는 Gateway의 명시
    # 주문/계좌, generated 수동 호환, 수동 TR proxy, private ingestion의
    # exact 파일에만 존재할 수 있다. 각 자동 origin의 tuple gate와 중첩된다.
    allowed_gateway_kis = {
        "apps/open-trading-api/api-gateway-go/handlers/broker_kis.go",
        # SPLIT §6 / P3-a: core history_cache owns the bounded cache; this
        # gateway transport alone issues its four fixed read-only chart tuples.
        "apps/open-trading-api/api-gateway-go/handlers/history_cache_kis.go",
        # SPLIT §9 / P3-e/e2: core ls_api compatibility routes delegate KR
        # stock information to this fixed GET/TR bridge; no caller URL/method.
        "apps/open-trading-api/api-gateway-go/handlers/wts_stock_info.go",
        # SPLIT §9-2 H2 / P3-h1: named investor boxes own these fixed GET tuples,
        # under the same market_data exact-tuple gate and shared call budget.
        "apps/open-trading-api/api-gateway-go/handlers/kis_investor_rest.go",
        # N1 달력 정본의 immutable provider cache: 국내 CTCA0903R은 KST 일자별
        # 1회, 미국은 exact-date KIS DJI + LS SPY 증거만 수집한다.
        "apps/open-trading-api/api-gateway-go/handlers/market_calendar.go",
        "apps/open-trading-api/api-gateway-go/handlers/kis_normalize.go",
        # 사용자 2026-09-01 결정: 아래 한 파일만 0403/0433/0416 투자자
        # market_data 예외 transport를 소유한다. client exact tuple gate와 중첩.
        "apps/open-trading-api/api-gateway-go/handlers/kis_investor_surface.go",
        # Phase-3 수동 자격증명 검증: operator challenge/원장 뒤 고정
        # 삼성전자 현재가 조회 1건만 허용하며 자동 스케줄·키움 호출은 없다.
        "apps/open-trading-api/api-gateway-go/handlers/system_ops.go",
        # U2 전 계좌 read는 portfolio_read exact 3-tuple이고, HTTP GET은
        # 무토큰 exact DTO다. snapshot mutation만 operator 원장을 재사용한다.
        "apps/open-trading-api/api-gateway-go/handlers/portfolio_source.go",
        "apps/open-trading-api/api-gateway-go/handlers/tr_proxy.go",
        # AU-W-COST-F4 (사용자 결정 13): 국내 ETF 과세 유형은 한투 주식기본조회
        # CTPF1002R 한 tuple 만 market_data origin 으로 종목·KST 일자별 1회 읽는다.
        "apps/open-trading-api/api-gateway-go/handlers/etf_tax_source.go",
    }
    unexpected_gateway_kis = []
    go_runtime_root = ROOT / "apps/open-trading-api"
    go_runtime_files = sorted(go_runtime_root.rglob("*.go"))
    for path in go_runtime_files:
        if path.name.endswith("_test.go"):
            continue
        source = path.read_text(encoding="utf-8")
        relative = path.relative_to(ROOT).as_posix()
        if any(call in source for call in (
            "KIS.Call(", "KIS.CallWithHeaders(", "KIS.CallWithHeadersLimitBeforeSend("
        )) and relative not in allowed_gateway_kis:
            unexpected_gateway_kis.append(path.relative_to(ROOT).as_posix())
    assert unexpected_gateway_kis == []

    # File admission does not grant an origin arbitrary outbound access.
    client = _read("apps/open-trading-api/api-gateway-go/kis/client.go")
    assert normalize_source('origin != "market_data" || !allowedAutomaticMarketData(method, path, trID)') in normalize_source(client)
    assert normalize_source('history := historyCollectionTuple(origin, method, path, trID)') in normalize_source(client)
    assert normalize_source('if !haltStatus && !history && origin != "execution" && origin != "manual"') in normalize_source(client)
    assert 'KIS outbound origin %q is denied' in client
    automatic = client.split("func allowedAutomaticMarketData", 1)[1].split("func allowedPortfolioRead", 1)[0]
    assert normalize_source('if strings.ToUpper(strings.TrimSpace(method)) != http.MethodGet {') in normalize_source(automatic)
    assert normalize_source('if path == candidate.path && trID == candidate.trID {') in normalize_source(automatic)
    assert normalize_source('return false') in normalize_source(automatic)
    history_gate = _read("apps/open-trading-api/api-gateway-go/kis/history_cache.go")
    assert normalize_source('if origin != "history_cache" || method != http.MethodGet {') in normalize_source(history_gate)
    assert set(re.findall(r'path == "([^"]+)" && tr == "([^"]+)"', history_gate)) == {
        ("/uapi/domestic-stock/v1/quotations/inquire-daily-itemchartprice", "FHKST03010100"),
        ("/uapi/domestic-stock/v1/quotations/inquire-time-dailychartprice", "FHKST03010230"),
        ("/uapi/domestic-stock/v1/quotations/inquire-daily-indexchartprice", "FHKUP03500100"),
        ("/uapi/domestic-stock/v1/quotations/inquire-time-indexchartprice", "FHKUP03500200"),
    }
    stock_info = _read("apps/open-trading-api/api-gateway-go/handlers/wts_stock_info.go")
    assert '지원하지 않는 종목 정보 조회입니다. 조회 항목을 다시 선택해 주세요.' in stock_info
    assert normalize_source('d.KIS.CallWithHeaders(marketDataKISContext(c.Context()), "default", "prod", http.MethodGet') in normalize_source(stock_info)
    investor_rest = _read("apps/open-trading-api/api-gateway-go/handlers/kis_investor_rest.go")
    assert normalize_source('d.KIS.Call(marketDataKISContext(ctx), "default", "prod", http.MethodGet, box.path, box.tr') in normalize_source(investor_rest)

    gateway_main = _read("apps/open-trading-api/api-gateway-go/main.go")
    portfolio_http = _read(
        "apps/open-trading-api/api-gateway-go/handlers/portfolio_http.go"
    )
    assert normalize_source('RegisterPortfolioPublic(api.Group("/portfolio"), deps)') in normalize_source(gateway_main)
    assert normalize_source('RegisterPortfolio(api.Group("/portfolio", deps.Operator.RequireOperator), deps)') in normalize_source(gateway_main)
    assert normalize_source('OperationClass: "portfolio_snapshot_capture"') in normalize_source(portfolio_http)
    assert normalize_source('authorizeOperatorOperation(c, deps, binding, body.ChallengeID)') in normalize_source(portfolio_http)
    assert "RecordLedgerResult(" in portfolio_http
    portfolio_public = _read(
        "apps/open-trading-api/api-gateway-go/handlers/portfolio_public.go"
    )
    for route in ("snapshots", "overview", "performance", "public-performance"):
        assert f'group.Get("/{route}"' in portfolio_public
    portfolio_source = _read(
        "apps/open-trading-api/api-gateway-go/handlers/portfolio_source.go"
    )
    assert portfolio_source.count("portfolioReadKISContext(ctx)") == 3
    assert "manualKISContext" not in portfolio_source
    assert normalize_source('request.Mode == portfoliomodel.RefreshDailyFull') in normalize_source(portfolio_source)
    assert normalize_source('if includeLedger {') in normalize_source(portfolio_source)

    system_ops = _read(
        "apps/open-trading-api/api-gateway-go/handlers/system_ops.go"
    )
    assert normalize_source('d.KIS.Call(manualKISOperationContext(ctx)') in normalize_source(system_ops)
    assert normalize_source('"/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100"') in normalize_source(system_ops)
    assert '"FID_INPUT_ISCD": "005930"' in system_ops

    # Auth manager의 tokenP는 KIS client보다 앞에서 직접 송신한다. 현재 호출점
    # 전부가 manual/execution origin을 명시하고, Manager 자체도 미분류를 거부해야 한다.
    token_calls: list[tuple[str, str]] = []
    token_pattern = re.compile(
        r"d\.Auth\.Token\(\s*(manualKISContext|executionKISContext)\(c\)",
        re.MULTILINE,
    )
    for path in go_runtime_files:
        if path.name.endswith("_test.go"):
            continue
        source = path.read_text(encoding="utf-8")
        direct_count = source.count("d.Auth.Token(")
        if direct_count == 0:
            continue
        matches = token_pattern.findall(source)
        assert len(matches) == direct_count, path.relative_to(ROOT).as_posix()
        token_calls.extend((path.relative_to(ROOT).as_posix(), origin) for origin in matches)
    assert sorted(token_calls) == sorted(
        [
            ("apps/open-trading-api/api-gateway-go/handlers/auth.go", "manualKISContext"),
            ("apps/open-trading-api/api-gateway-go/handlers/auth.go", "manualKISContext"),
            ("apps/open-trading-api/api-gateway-go/handlers/mutation_dry_run.go", "executionKISContext"),
            ("apps/open-trading-api/api-gateway-go/handlers/proxy.go", "executionKISContext"),
        ]
    )
    gateway_auth = _read("apps/open-trading-api/api-gateway-go/auth/auth.go")
    assert 'KIS token origin %q is denied' in gateway_auth

    # Core에서 레거시 KIS chart 함수의 호출을 새 파일에 다시 붙이지 못하게 한다.
    core_root = ROOT / "apps/open-trading-api/core-engine-rust/src"
    unexpected_core_kis = []
    for path in core_root.rglob("*.rs"):
        if path.name == "kis_rest.rs":
            continue
        source = path.read_text(encoding="utf-8")
        if "kis_rest::fetch_" in source or 'credentials(Mode::Prod, "market_data")' in source:
            unexpected_core_kis.append(path.relative_to(ROOT).as_posix())
    assert unexpected_core_kis == []

    # 현재 배포되는 Python 분석/백테스트 경로도 파일 목록 고정 없이 전수 검사한다.
    python_roots = (
        ROOT / "apps/context-service/service",
        ROOT / "apps/tradingagents/tradingagents",
        ROOT / "scripts",
    )
    forbidden_python = (
        "/api/domestic-stock/quote/inquire-time-dailychartprice",
        "/api/overseas-stock/quote/inquire-daily-chartprice",
        "/oauth2/tokenP",
        "HDFSASP0",
    )
    unexpected_python_kis = []
    for root in python_roots:
        for path in root.rglob("*.py"):
            source = path.read_text(encoding="utf-8")
            for token in forbidden_python:
                if token in source:
                    unexpected_python_kis.append(f"{path.relative_to(ROOT).as_posix()}:{token}")
    assert unexpected_python_kis == []

    auto_consumers = {
        "apps/open-trading-api/core-engine-rust/src/series_fetch.rs": (
            "/api/domestic-stock/quote/inquire-",
            "/api/overseas-stock/quote/inquire-",
        ),
        "apps/tradingagents/tradingagents/dataflows/advanced_market_data.py": (
            "HDFSASP0",
            "inquire-asking-price",
        ),
    }
    reintroduced = []
    for relative, forbidden_tokens in auto_consumers.items():
        source = _read(relative)
        for token in forbidden_tokens:
            if token in source:
                reintroduced.append(f"{relative}:{token}")
    assert reintroduced == []


def test_custom_live_root_and_cache_chart_route_precedes_generated_kis_route() -> None:
    market = _read("apps/open-trading-api/api-gateway-go/handlers/market.go")
    index_handler = _read(
        "apps/open-trading-api/api-gateway-go/handlers/market_index_time.go"
    )
    watch_gateway = _read(
        "apps/open-trading-api/core-engine-rust/src/watch_bot/gateway.rs"
    )

    custom = 'g.Get("/inquire-index-timeprice", marketIndexTimeprice(d))'
    generated = "RegisterDomesticStockQuoteGenerated(g, d)"
    assert 0 <= market.index(custom) < market.index(generated)
    assert '"/api/ls/index-quote/"' in index_handler
    assert normalize_source('fetchIndexChartCache(c.UserContext(), d, params["FID_INPUT_ISCD"]') in normalize_source(index_handler)
    # Display observations are intentionally decoded separately from trading
    # bars. Preserve the core-only boundary and validate both arrays.
    display = _read("apps/open-trading-api/api-gateway-go/handlers/market_index_cache.go")
    assert 'd.RustEngine' in display and '"/api/history-cache"' in display
    for forbidden in ("fetchChartCache(", "fetchCoreCandlePayload(", "/api/candles",
                      "d.KIS", "d.LS", "CallKIS", "inquire-", "openapi.koreainvestment"):
        assert forbidden not in display
    for guard in ("out.Key != key", "out.Source != source", "out.AsOf != asOf",
                  "out.Bars == nil", 'out.Health == ""',
                  "[][]chartCacheBar{out.Bars, out.DisplayBars}",
                  "math.IsNaN(n)", "math.IsInf(n, 0)", "c.Ts <= previous",
                  "firstPeriod, lastPeriod := chartPeriodDate(start, period), chartPeriodDate(end, period)",
                  "periodDate := chartPeriodDate(at, period)",
                  "periodDate < firstPeriod", "periodDate > lastPeriod",
                  "future", "c.Low <= 0", "c.High < c.Open", "c.High < c.Close",
                  "c.Low > c.Open", "c.Low > c.Close", "c.Volume < 0",
                  'bar.State != "Closed"', 'bar.State != "Forming"',
                  "bar.Settlement > now.Unix()"):
        assert normalize_source(guard) in normalize_source(display), guard
    assert "fetchCoreCandlePayload(" not in index_handler
    assert "/api/candles" not in index_handler
    # SPLIT §9 / P3-e retains the compatibility URL, but its live owner now
    # calls KIS FHPUP02100000. SPLIT-P3K history uses the §6 cache.
    assert re.search(r'"source":\s*"kis-FHPUP02100000"', index_handler)
    ls_api = _read("apps/open-trading-api/core-engine-rust/src/ls_api.rs")
    quote = ls_api.split("pub(crate) async fn ls_index_quote(", 1)[1].split("fn is_index_quote_upcode", 1)[0]
    assert 'wts_kis(' in quote and '"FHPUP02100000"' in quote
    assert 'fetch_index_quote(' not in quote
    assert re.search(r'"chart_source":\s*"history-cache:KIS"', index_handler)
    assert '"/api/ls/index-minute/"' not in index_handler
    assert "inquire-index-timeprice" in watch_gateway


def test_backtest_and_strategy_preview_execute_do_not_issue_kis_tokenp() -> None:
    strategies = _read("apps/open-trading-api/api-gateway-go/handlers/strategies.go")
    proxy = _read("apps/open-trading-api/api-gateway-go/handlers/proxy.go")

    execute = strategies.split('g.Post("/execute"', 1)[1].split('g.Post("/validate"', 1)[0]
    validate = strategies.split('g.Post("/validate"', 1)[1].split('g.Post("/build"', 1)[0]
    assert "proxyToRust" in execute and "forwardRustJSONWithAuth" not in execute
    assert "proxyToRust" in validate and "forwardRustJSONWithAuth" not in validate
    # Legacy creation routes answer 410 Gone and never forward or inject auth.
    for route in ('g.Post("/build", strategyCreationGone)', 'g.Post("/preview", strategyCreationGone)',
                  'g.Get("/indicators", strategyCreationGone)'):
        assert route in strategies, route
    gone = strategies.split("func strategyCreationGone", 1)[1]
    assert "StatusGone" in gone and "STRATEGY_CREATION_MOVED_TO_BACKTEST" in gone
    assert "proxyToRust" not in gone and "forwardRustJSONWithAuth" not in gone
    # Auth injection helper remains solely for explicit KIS execution proxy calls.
    assert "callJSONWithAuthMutate" in proxy


def test_sec_and_kis_websocket_external_credentials_are_explicit_allowlists() -> None:
    sec_sources = _read(
        "apps/tradingagents/tradingagents/dataflows/sec_sources.py"
    )
    ws = _read("apps/open-trading-api/core-engine-rust/src/ws.rs")
    fill_runtime = _read("apps/open-trading-api/core-engine-rust/src/watch_bot/fill_runtime.rs")

    assert "import requests" not in sec_sources
    assert "class SecDirectEgressDisabled" in sec_sources
    assert sec_sources.count("raise SecDirectEgressDisabled(") >= 2
    assert "fn is_kis_execution_notice_tr_id" in ws
    # Gateway mode must close both entries into the core KIS socket path;
    # socket mode stays available for the fixed rollback order.
    assert "KIS execution notices use the gateway fill stream" in ws
    assert normalize_source('Ok(crate::watch_bot::FillNoticeMode::Socket)', language="rust") in normalize_source(ws, language="rust")
    assert "run_kis_gateway_connection(" in fill_runtime
    assert "FillNoticeMode::Gateway" in fill_runtime
    assert normalize_source('connect_kis_upstream(&state, mode, &app_key, &app_sec, "execution")', language="rust") in normalize_source(ws, language="rust")
    for market_data_tr in ("HDFSASP0", "H0STASP0", "H0STCNT0"):
        assert market_data_tr in ws
    assert '"market_data").await' not in ws


def test_k2_ls_meaning_preservation_and_cftc_admission_are_wired() -> None:
    cftc = _read("apps/context-service/service/providers/adapters/us_cftc.py")
    context_app = _read("apps/context-service/service/app.py")
    ls_api = _read("apps/open-trading-api/core-engine-rust/src/ls_api.rs")
    ls_rest = _read("apps/open-trading-api/core-engine-rust/src/ls_rest.rs")
    gateway_market = _read("apps/open-trading-api/api-gateway-go/handlers/market.go")
    gateway_us = _read(
        "apps/open-trading-api/api-gateway-go/handlers/overseas_index_time.go"
    )
    market_net_buy = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/app/markets/investor-aggregates/market-net-buy.ts"
    )
    us_live = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/us.ts"
    )

    assert "allow_refresh: bool = False" in cftc
    assert 'result="refresh_not_admitted"' in cftc
    assert 'outcome="sent"' in cftc and 'outcome="skipped"' in cftc
    assert '@app.post("/api/ops/cftc/refresh")' in context_app
    assert "confirm_external_contact" in context_app
    assert normalize_source('origin.startswith("isolated_probe:")', language="python") in normalize_source(context_app, language="python")

    # SPLIT §9 / P3-e: KR fundamentals use KIS; the legacy LS functions stay
    # until P4. US hero g3101 and its unsupported market-cap meaning stay LS.
    assert "g3101" in ls_rest
    assert '"g3101"' in ls_api
    fundamentals = ls_api.split("pub(crate) async fn ls_domestic_fundamentals(", 1)[1].split("pub(crate) struct LsOverseasQuoteDetailQuery", 1)[0]
    for tr in ("FHKST01010100", "FHKST66430300", "CTPF1002R"):
        assert f'"{tr}"' in fundamentals
    assert 'wts_kis(' in fundamentals
    assert 'ls_rest::' not in fundamentals
    assert normalize_source('let axis = kis_axis(&exchange)', language="rust") in normalize_source(fundamentals, language="rust")
    assert 'missing or blank provider fields remain null' in fundamentals
    assert 'financial/basic information is issuer-level, independent of the selected quote venue' in fundamentals
    assert "fetch_domestic_future_multi_quotes" not in ls_rest
    assert '"multi_quotes"' not in ls_api
    assert '"market_cap_status": "unsupported"' in ls_api
    assert '"/api/ls/domestic-fundamentals/"' in gateway_market
    assert '"/api/ls/overseas-quote/"' in gateway_us
    assert "getInvestorDailyTrend" in market_net_buy
    assert "basisDate: latest.date" in market_net_buy
    assert "todayYmdKst" not in market_net_buy
    assert "getOverseasQuoteDetail" in us_live
    # D2 hides TR/status jargon, while missing LS detail stays explicit.
    assert normalize_source('getOverseasQuoteDetail(symbol, exchange, { signal }).catch(() => null)', language="ts") in normalize_source(us_live, language="ts")
    assert normalize_source('if (!d && !detail) throw new Error("종목 정보를 불러올 수 없습니다.")', language="ts") in normalize_source(us_live, language="ts")
    assert '"일부 종목 정보를 불러올 수 없습니다."' in us_live
    # LS g3101 does not claim market cap; Finnhub issuer data supplies the display.
    stock_info = _read("apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/stock-info.ts")
    assert 'label: "시가총액"' in stock_info
    assert 'spec.label === "시가총액" && finnhub' in stock_info
    assert 'formatUsdFromMillion(toNumber(raw)!)' in stock_info
    assert 'market_cap' not in us_live.split("async function fetchHero", 1)[1].split("async function", 1)[0]


def test_coordinator_is_fail_closed_durable_and_uses_progress_not_daily_quota() -> None:
    coordinator = _read("apps/open-trading-api/ls-coordinator/coordinator.go")
    gateway = _read("apps/open-trading-api/api-gateway-go/ls/coordinator.go")
    gateway_symbols = _read(
        "apps/open-trading-api/api-gateway-go/handlers/symbols.go"
    )
    feed = _read("apps/open-trading-api/ls-market-feed/coordinator.go")
    feed_auth = _read("apps/open-trading-api/ls-market-feed/auth.go")
    feed_universe = _read("apps/open-trading-api/ls-market-feed/universe.go")
    ls_rest = _read("apps/open-trading-api/core-engine-rust/src/ls_rest.rs")
    rust_coordinator = _read(
        "apps/open-trading-api/core-engine-rust/src/ls_coordinator.rs"
    )
    python_coordinator = _read("scripts/ls_request_coordinator.py")
    frontend_execution = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/types/execution.ts"
    )
    frontend_live = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/useDeskLiveData.ts"
    )
    trend_recorder = _read(
        "apps/open-trading-api/api-gateway-go/handlers/market_trends.go"
    )
    trend_storage = _read(
        "apps/open-trading-api/api-gateway-go/handlers/market_trends_storage.go"
    )

    assert "reportIsRunaway" in coordinator
    assert "repeatedCursor" in coordinator
    assert "runawayExpectedMultiplier" in coordinator
    assert "restoreRateState" in coordinator
    assert "rotateLedgerIfNeeded" in coordinator
    assert "migrateLedgerModes" in coordinator
    assert "shutdown_reject" in coordinator
    assert "restart_restore" in coordinator
    assert "0o640" in coordinator and "0o750" in coordinator
    assert "standalone LS REST is disabled" in gateway
    assert '"/v2/execute"' in gateway
    assert "OutcomeUnknown" in gateway
    # g3190 is the sole multi-page Gateway caller. It is a documented local
    # exception to per-permit done:true: at most 20 pages per group, with
    # repeated cursors and exhausted page budgets returning incomplete errors.
    gateway_symbols = code_without_comments(gateway_symbols)
    page_limit = re.search(r"(?m)^[ \t]*lsOverseasMaxPages\s*=\s*([1-9][\d_]*)\s*(?=\n|$)", gateway_symbols)
    assert page_limit and int(page_limit[1].replace("_", "")) == 20
    assert len(re.findall(r"\.\s*CallWithContinuation\s*\(", gateway_symbols)) == 1
    declaration = re.search(
        r"func\s*\(\s*s\s*\*\s*lsOverseasSymbolStore\s*\)\s*fetch\s*\(",
        gateway_symbols,
    )
    assert declaration is not None
    fetch = re.split(r"(?m)^\s*func\b", gateway_symbols[declaration.end():], maxsplit=1)[0]
    # symbols_g3190_pages_test.go::TestG3190IncompletePagesNeverCache covers
    # limit/cursor-repeat/empty-continuing behavior. Keep each corresponding
    # control-flow unit here; do not pin the layout of the whole function body.
    loop = re.search(r"\bfor\s+([^;]+);([^;]+);([^{}]+)\{", fetch)
    assert loop is not None
    assert tuple(normalize_source(part) for part in loop.groups()) == tuple(
        normalize_source(part) for part in
        ("page := 0", "page < lsOverseasMaxPages", "page++")
    )
    assert normalize_source('seenCursors := map[string]bool{"": true}') in normalize_source(fetch)
    stop_guard = next(
        (match for match in re.finditer(r"\bif\s+([^{}]+)\{([^{}]*)\}", fetch)
         if normalize_source(match[1]) == normalize_source(
             'len(rows) == 0 || next == "" || seenCursors[next]')),
        None,
    )
    assert stop_guard is not None
    assert normalize_source(stop_guard[2]).startswith(normalize_source("return nil, fmt.Errorf("))
    advance = normalize_source(fetch[stop_guard.end():])
    assert advance.startswith(normalize_source("seenCursors[next] = true cursor = next"))
    assert normalize_source(fetch).endswith(normalize_source(
        '} return nil, fmt.Errorf("ls g3190 incomplete group %s: page limit %d reached", '
        'exgubun, lsOverseasMaxPages) }'
    ))
    assert "standalone LS feed REST is disabled" in feed
    assert normalize_source('maxAttempts := 3') in normalize_source(gateway)
    assert '"/v2/execute"' in feed
    assert "retryableLSResult" not in feed_auth
    assert "retryableLSResult" not in feed_universe
    assert "fn ls_retry_delay" in ls_rest
    assert normalize_source('let coordinator = crate::ls_coordinator::Client::from_env()?', language="rust") in normalize_source(ls_rest, language="rust")
    assert "self.pace().await" not in ls_rest
    assert "fn coordinator_retry_delay" in rust_coordinator
    assert "pub struct ExecuteResponse" in rust_coordinator
    assert "outcome_unknown" in rust_coordinator
    assert 'send_coordinated(' in ls_rest
    assert "200 * attempt" not in rust_coordinator
    assert normalize_source('random.uniform(0.8, 1.2)', language="python") in normalize_source(python_coordinator, language="python")
    assert "2**attempt" in python_coordinator
    # P4b removed consumer-owned full-history wrappers. The background writer
    # and explicit today-leg APIs remain, but a read miss must enter E1 instead.
    assert "fetch_minute_chart_interactive" not in ls_rest
    assert "fetch_daily_chart_interactive" not in ls_rest
    assert '"interactive-market-data"' in ls_rest
    assert "InvalidExecutionBrokerProviderError" in frontend_execution
    assert normalize_source('throw new InvalidExecutionBrokerProviderError(value)', language="ts") in normalize_source(frontend_execution, language="ts")
    assert normalize_source('const executionReady = ready && pageVisible && authenticated', language="ts") in normalize_source(frontend_live, language="ts")
    assert normalize_source('batchCache := map[string]trendBatchResult{}') in normalize_source(trend_recorder)
    assert normalize_source('len(cfg.Domestic) == 0 && len(cfg.Overseas) == 0') in normalize_source(trend_storage)


def test_execution_account_and_orders_use_shared_scoped_singleflight() -> None:
    client = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/lib/api/client.ts"
    )
    account = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/lib/api/account.ts"
    )
    orders = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/lib/api/orders.ts"
    )
    overseas = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/lib/api/overseas-market.ts"
    )
    kr_live = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/kr.ts"
    )

    assert "apiGetSharedExecution" in client
    for scope in (
        "getStoredUserId()",
        "getStoredTradeMode()",
        "getStoredExecutionBroker()",
        "getStoredExecutionProfile()",
    ):
        assert scope in client
    assert "sharedExecutionReads.delete(key)" in client
    assert "apiGetSharedExecution" in account
    assert orders.count("apiGetSharedExecution") >= 4
    assert overseas.count("apiGetSharedExecution") >= 3
    assert normalize_source('getOrdersAccount()', language="ts") in normalize_source(kr_live, language="ts")
    assert "getBalance()" not in kr_live
    assert "getHoldings()" not in kr_live


def test_ui_context_and_watch_bot_use_ls_without_generated_kis_consumers() -> None:
    kr_desk = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/kr.ts"
    )
    investor_board = _read(
        "apps/open-trading-api/strategy_builder/frontend/src/app/markets/investor-aggregates/market-net-buy.ts"
    )
    kr_registry = _read("apps/context-service/service/providers/kr_task_registry.py")
    us_micro = _read(
        "apps/context-service/service/providers/adapters/us_microstructure.py"
    )
    cftc = _read("apps/context-service/service/providers/adapters/us_cftc.py")
    advanced = _read(
        "apps/tradingagents/tradingagents/dataflows/advanced_market_data.py"
    )
    watch_gateway = _read(
        "apps/open-trading-api/core-engine-rust/src/watch_bot/gateway.rs"
    )
    investor_desk = _read(
        "apps/open-trading-api/api-gateway-go/handlers/market_investor_aggregate_desk.go"
    )

    assert "getInquireInvestorTimeByMarket" not in kr_desk
    # 생성 KIS consumer를 되살린 것이 아니라 Gateway 영속 recorder 계약을 쓴다.
    assert "KIS 0403 영속 이력(KRX)" in kr_desk
    assert "fetchSessionBatchQuotes" not in kr_desk
    assert "getOrderbook(" not in kr_desk
    assert "function selectedSessionMarket" in kr_desk
    assert normalize_source('session !== "J" && session !== "NX" && session !== "UN"', language="ts") in normalize_source(kr_desk, language="ts")
    assert normalize_source('return [session];', language="ts") in normalize_source(kr_desk, language="ts")
    assert "getInquireInvestorDailyByMarket" not in investor_board
    assert normalize_source('getInvestorDailyTrend(SCOPE_MARKET[scope], "K")', language="ts") in normalize_source(investor_board, language="ts")
    assert "basisDate: latest.date" in investor_board
    assert "todayYmdKst" not in investor_board
    kr_groups = kr_registry.split("KR_GROUP_TASKS", 1)[1].split("def build_kr_named_tasks", 1)[0]
    assert '"market_microstructure",' in kr_groups
    assert '"short_loan_summary"' not in kr_groups
    overview = us_micro.split("def get_market_microstructure_overview", 1)[1]
    assert normalize_source('("orderbook", get_realtime_quote_orderbook)', language="python") in normalize_source(overview, language="python")
    assert normalize_source('("derivatives_context", get_us_derivatives_context_summary)', language="python") in normalize_source(overview, language="python")
    # 사용자 2026-09-02 P3R-B v3: KIS CME 소비 티어는 폐기한다. LS
    # o3101/o3105/o3106 observer 진단은 별도 운영 도구에만 보존한다.
    assert "/overseas-fo/quote/inquire-price" not in us_micro
    assert "HHDFC55010000" not in us_micro
    assert "/overseas-fo/quote/ls-proxy/" not in us_micro
    assert '"In-house QQQ/SPY (Fallback)"' in us_micro
    assert '"volume": None' in us_micro
    assert '"vwap": None' in us_micro
    assert "no second-tier or guessed-contract value" in us_micro
    observer = _read("scripts/observe-ls-live-gates.py")
    assert '"o3101"' in observer
    assert '"o3105"' in observer
    assert '"o3106"' in observer
    assert '"NQ": {' in cftc and '"209742"' in cftc
    assert '"ES": {' in cftc and '"13874A"' in cftc
    assert "HDFSASP0" not in advanced
    assert "inquire-asking-price" not in advanced
    assert 'scope="market"' in advanced
    assert "inquire-index-price" not in watch_gateway
    assert "inquire-index-timeprice" in watch_gateway
    assert "/api/domestic-stock/quote/prices" not in watch_gateway
    assert "WATCH_BOT_BATCH_MARKETS" not in watch_gateway
    # W1 사용자 결정: 투자자 집계만 공식 0440 단일 tuple을 exact 예외로 쓴다.
    assert normalize_source('kisInvestorAggregatePath        = "/uapi/domestic-stock/v1/quotations/foreign-institution-total"') in normalize_source(investor_desk)
    assert normalize_source('kisInvestorAggregateTRID        = "FHPTJ04400000"') in normalize_source(investor_desk)
    assert normalize_source('validKISInvestorQuery(kisInvestorAggregatePath, kisInvestorAggregateTRID, query)') in normalize_source(investor_desk)
    assert "fetchCachedInvestorAggregateKIS" in investor_desk
    assert 'aggregateSource == "ls-store"' not in investor_desk


def test_retired_u3_investor_observer_is_network_free() -> None:
    """LS BMT/UBT/NBT 제거(U20) 뒤 남은 호스트 타이머는 네트워크 없이 75로 끝난다."""

    observer = _read("scripts/observe-ls-live-gates.py")
    feed_bus = _read("apps/open-trading-api/ls-market-feed/redisbus.go")
    retired = observer.split("def retired_investor_timer", 1)[1].split("\ndef ", 1)[0]

    assert '"investor": retired_investor_timer' in observer
    assert "subscribe(" not in retired and "urlopen" not in retired
    assert "return 75" in retired
    assert "md:investor" not in feed_bus


def test_engine_series_fetch_has_no_automatic_kis_data_fallback() -> None:
    series_fetch = _read(
        "apps/open-trading-api/core-engine-rust/src/series_fetch.rs"
    )
    assert "kis_rest" not in series_fetch


def test_k4_master_legacy_and_runtime_documentation_gates_are_fail_closed() -> None:
    feed_universe = _read("apps/open-trading-api/ls-market-feed/universe.go")
    rust_master = _read("apps/open-trading-api/core-engine-rust/src/master.rs")
    compose = _read("docker-compose.yml")
    openapi = _read("docs/open-trading-api/openapi.yaml")
    structure = _read("PROJECT_STRUCTURE_AND_SERVICES.md")

    fetch = feed_universe.split("func FetchUniverse", 1)[1]
    # SPLIT §9 / P3-e: core master.rs is the sole official KIS file downloader;
    # feed consumes its receipt and catalog without an LS REST fallback.
    assert normalize_source('filepath.Join(filepath.Dir(root), "kr", "symbols.json")') in normalize_source(fetch)
    assert '"kis-master-date.txt"' in fetch
    assert 'KIS domestic master has not been refreshed' in fetch
    assert 'KIS domestic master returned no valid symbols' in fetch
    symbol_bodies = re.findall(r"\bSymbol\s*\{([^{}]*)\}", code_without_comments(fetch))
    assert len(symbol_bodies) == len(re.findall(r"\bSymbol\s*\{", code_without_comments(fetch))) == 1
    entries = parse_entries(symbol_bodies[0], r"\s*(\w+)\s*:\s*([^,{}]+?)\s*(?:,\s*|$)")
    fields = dict(entries)
    assert len(entries) == len(fields), "duplicate Symbol field"
    assert {key: normalize_source(fields[key]) for key in ("ETFGubun", "SecurityGroup", "IsSpac")} == {
        key: normalize_source(value)
        for key, value in {"ETFGubun": "row.ETF", "SecurityGroup": "row.Group", "IsSpac": "row.Spac"}.items()
    }
    assert '"t8436"' not in fetch and '"t8430"' not in fetch
    assert 'CallLS' not in fetch
    refresh = rust_master.split("async fn refresh_kis_domestic_at", 1)[1].split("#[cfg(test)]", 1)[0]
    for filename in ("kospi_code.mst.zip", "kosdaq_code.mst.zip"):
        assert f'"{filename}"' in refresh
    assert normalize_source('symbols.extend(parse_kis_domestic_master(&mst, market)?)', language="rust") in normalize_source(refresh, language="rust")
    assert refresh.index('write_domestic_json(path, &symbols)?') < refresh.index('write_atomic(&receipt, &today)?')
    for failure in ("invalid CP949 master", "truncated KIS master record", "empty KIS master", "KIS master contains duplicate codes"):
        assert failure in refresh
    assert normalize_source('\'1\' | \'2\' => "1".to_string()', language="rust") in normalize_source(refresh, language="rust")
    assert normalize_source('\'3\' | \'4\' => "2".to_string()', language="rust") in normalize_source(refresh, language="rust")
    assert "is_spac: spac == 'Y'" in refresh
    assert "pub async fn collect_all" not in rust_master

    assert "KIS_API_BASE_URL:" not in compose
    assert "x-runtime-market-data-policy:" in openapi
    assert "explicit-manual-compatibility-only" in openapi
    assert "결손을 KIS 시세로 자동 보충하지 않으며" in structure


def test_p3k3_product_history_is_bounded_kis_display_without_store() -> None:
    history = _read("apps/open-trading-api/api-gateway-go/handlers/product_market_history.go")
    client = _read("apps/open-trading-api/api-gateway-go/kis/client.go")
    capability = _read("apps/open-trading-api/api-gateway-go/handlers/product_market_capabilities.go")
    assert "/api/candles/history/" not in history
    assert "RustEngine" not in history
    assert "marketDataKISContext(ctx)" in history
    assert normalize_source('waitInvestorFlowCallSlot()') in normalize_source(history)
    assert "kisRestCacheTTL, kisRestCacheTTL" in history
    assert "seedGatedProductMarketCapabilities" not in capability
    automatic = client.split("func allowedAutomaticMarketData", 1)[1].split("// Call invokes", 1)[0]
    for path, tr in (
        ("/uapi/domestic-futureoption/v1/quotations/inquire-daily-fuopchartprice", "FHKIF03020100"),
        ("/uapi/domestic-futureoption/v1/quotations/inquire-time-fuopchartprice", "FHKIF03020200"),
        ("/uapi/domestic-bond/v1/quotations/inquire-daily-itemchartprice", "FHKBJ773701C0"),
    ):
        assert path in history and tr in history
        assert path in automatic and tr in automatic
