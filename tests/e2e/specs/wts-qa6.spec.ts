/** WTS-QA6: local built candidate, synthetic reads only. Never submit a form. */
import path from "node:path";
import { mkdirSync, writeFileSync } from "node:fs";
import { test, expect } from "../support/n13-offline";
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const before = process.env.WTS_QA6_BEFORE === "1";
const artifacts = process.env.WTS_QA6_ARTIFACTS!;
test.use({ serviceWorkers: "block", launchOptions: { executablePath: "/usr/bin/google-chrome" }, colorScheme: "light" });
for (const market of ["kr", "us"] as const) {
  test(`WTS-QA6 ${market} display repairs`, async ({ page, isMobile }, info) => {
    test.setTimeout(120_000);
    page.setDefaultTimeout(12_000);
    await page.setViewportSize({ width: isMobile ? 393 : 1440, height: isMobile ? 851 : 1100 });
    await page.addInitScript(() => localStorage.setItem("theme", "light"));
    const prefix = `${info.project.name}-${market}`;
    mkdirSync(artifacts, { recursive: true });
    const reads: string[] = [], blocked: string[] = [], measurements: unknown[] = [];
    let populated = false, failed = false, stopSupported = market === "kr";
    const perf = { initial_capital: 100, current_equity: 100, cash_balance: 100, position_value: 0, realized_pnl: 0,
      unrealized_pnl: 0, total_pnl: 0, total_return_pct: 0, max_drawdown_pct: 0, closed_trades: 0,
      winning_trades: 0, losing_trades: 0, win_rate_pct: 0, day_start_equity: 100, peak_equity: 100 };
    const job = { id: "fixture", name: "확인할 작업", strategy_id: "fixture", strategy_name: "합성 전략", enabled: false,
      status: "stopped", stock_count: 0, performance: perf, account: {}, approval_policy_status: "admission_required",
      ownership_ambiguous_symbols: [market === "kr" ? "005930" : "AAPL"],
      approval_candidates: [{ id: "candidate", stock_code: market === "kr" ? "005930" : "AAPL", side: "buy", proposed_quantity: 1 }],
      currency: market === "kr" ? "KRW" : "USD" };
    const run = { run_id: `fixture-${market}`, status: "completed", ticker: market === "kr" ? "005930.KS" : "AAPL",
      created_at: "2026-11-05T10:00:00Z", selected_analysts: [], agent_status: {}, stats: {}, request: {},
      report_sections: { final_trade_decision: { title: "리서치 팀 결론", markdown: "### 결론\n**Action**: `매수`\n- [근거](https://example.invalid)" } },
      individual_report_sections: { trader: { title: "트레이딩 팀 계획", markdown: "### Plan\n**Reasoning**: _Hold_" } } };
    const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
    await page.route("**/api/**", async route => {
      const req = route.request(), url = new URL(req.url()), p = url.pathname.replace(/^\/(trading|watch-live)(?=\/api\/)/, "");
      if (req.method() !== "GET" || /\/preview(?:\?|$)/.test(req.url())) { blocked.push(`${req.method()} ${p}`); return route.abort(); }
      reads.push(p);
      if (p === "/api/auth/status") return route.fulfill(json({ authenticated: true, mode: "prod", mode_display: "실전투자" }));
      if (p === "/api/execution/providers") return route.fulfill(json({ providers: ["kis", "ls", "kiwoom", "toss"].map(provider => ({ provider, profiles: ["prod"], fill_kind: "execution" })) }));
      if (p === "/api/strategies") return route.fulfill(json({ strategies: [{ id: "fixture", name: "합성 전략", source: "local", params: [], trigger: "interval" }] }));
      if (p === "/api/symbols/search") return route.fulfill(json({ items: [{ code: "005930", name: "삼성전자", exchange: "kospi", exchange_name: "KOSPI" }] }));
      if (p === "/api/symbols/overseas/search") return route.fulfill(json({ items: [{ symbol: "AAPL", name: "애플", exchange: "NAS" }] }));
      if (/execution-capabilities$/.test(p)) return route.fulfill(json({ status: "success", data: { slicing: true, cancel: true, venue_candidates: [], broker_stop: stopSupported, bracket_oco: stopSupported, scheduled_order: false } }));
      if (/\/dashboard$/.test(p)) return failed ? route.fulfill(json({ status: "error", message: "작업 조회 실패" }, 503)) : route.fulfill(json({ status: "success", data: {
        user_id: "fixture", mode: "prod", workspace_kind: p.includes("live-order") ? "live-order" : "dry-run", kill_switch: false,
        settings: { paper_starting_cash: 100, commission_rate_pct: 0, tax_rate_pct: 0, slippage_rate_pct: 0 },
        account: { total_equity: 100, total_eval: 100, available_cash: 100 }, performance: perf,
        jobs: populated ? [job] : [], stocks: [], equity_tail: [], account_sources: [], portfolio_positions: [] } }));
      if (p === "/api/symbols/status") return route.fulfill(json({ kospi_count: 10, kosdaq_count: 10, needs_update: false }));
      if (p === "/api/system/status") return route.fulfill(json({ status: "healthy", readiness: { status: "ready", dependencies: [] }, api_usage: [], services: [{ name: "core-engine", status: "healthy" }], credentials: [{ id: "fixture", configured: true, last_result_class: "success" }] }));
      if (p === "/api/trading-agents/runs") return route.fulfill(json([run]));
      if (p === `/api/trading-agents/runs/${run.run_id}`) return route.fulfill(json(run));
      if (p === "/api/trading-agents/meta") return route.fulfill(json({ providers: [], analysts: [], market_profiles: [], research_depth_options: [], output_languages: [], defaults: {}, env_status: {} }));
      if (p.endsWith("/headlines")) return route.fulfill(json({ status: "ok", headline_entries: [{ title: "화면 안에서 제목과 원문을 읽을 수 있는 긴 뉴스 제목입니다", source: "합성 뉴스", published_at: "2026-11-05 10:00 UTC", link: "https://example.invalid/news", excerpt: "양 시장에서 같은 목록을 표시합니다." }] }));
      if (p.startsWith("/api/context/")) return route.fulfill(json({ status: "empty", data: {} }));
      if (["/api/markets/watchlists/domestic", "/api/markets/watchlists/overseas", "/api/markets/realtime/prices", "/api/markets/realtime/orderbook", "/api/markets/realtime/auction-indication", "/api/markets/realtime/stream", "/api/markets/realtime/orderbook-stream"].includes(p)) return route.fallback();
      // Explicitly unavailable optional reads never reach a service or become empty success.
      if (/^\/api\/(symbols|trading-agents|auto-trading|markets|account|auth|portfolio|backtest|system|files)\//.test(p)) return route.fulfill(json({ message: "합성 검사에서 제공하지 않는 자료" }, 503));
      return route.fallback();
    });
    const shot = async (name: string) => {
      await page.screenshot({ path: path.join(artifacts, `${prefix}-${name}.png`), fullPage: true });
      measurements.push({ name, width: await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth) });
    };
    if (process.env.WTS_QA6_STATUS_ONLY === "1") {
      // A preserved baseline build retains its original local gateway URL.
      // Own its session read as well; no cross-origin request is forwarded.
      await page.route("**/auth/status", route => new URL(route.request().url()).pathname === "/auth/status"
        ? route.fulfill(json({ configured: true, authenticated: true })) : route.fallback());
      await page.goto(`${gateway}/trading/system/status`, { waitUntil: "networkidle" });
      await expect(page.getByText(before ? "거래 엔진" : "거래 서비스", { exact: true }).first()).toBeVisible();
      await expect(page.getByText(before ? "자격증명" : "연결 정보", { exact: true }).first()).toBeVisible();
      await shot("status");
      return;
    }
    await page.goto(`${gateway}/watch-live/watch-bot`, { waitUntil: "networkidle" });
    await expect(page.getByRole("button", { name: "새 작업", exact: true })).toBeVisible();
    if (!before) for (const title of ["기존 실전 작업 승인 방식", "작업 보유 수량 확인", "실주문 승인 대기"]) await expect(page.getByText(title, { exact: true })).toHaveCount(0);
    await shot("empty-live");
    for (const kind of ["live", "dry"]) {
      await page.goto(`${gateway}/${kind === "live" ? "watch-live" : "trading"}/watch-bot`, { waitUntil: "networkidle" });
      await page.getByRole("button", { name: "새 작업", exact: true }).click();
      const dialog = page.getByRole("dialog", { name: /새 워치봇 작업/ });
      await dialog.getByRole("button", { name: /2\. 감시 종목/ }).click();
      await dialog.getByPlaceholder("국장·미장 종목명·코드 검색").fill(market === "kr" ? "005930" : "AAPL");
      await dialog.getByRole("button", { name: market === "kr" ? /삼성전자.*005930/ : /애플.*AAPL/ }).click();
      await dialog.getByRole("button", { name: /3\. 얼마나/ }).click();
      if (!before) await expect(dialog).not.toContainText("잡 전체");
      await shot(`${kind}-size`);
      await dialog.getByRole("button", { name: /4\. 리스크/ }).click();
      if (!before) await expect(dialog.getByText("증권사 보호 주문 사용", { exact: true })).toHaveCount(stopSupported ? 1 : 0);
      await shot(`${kind}-risk`);
      await dialog.getByRole("button", { name: /5\. 비용/ }).click();
      await dialog.getByText("고급 주문 설정", { exact: false }).click();
      if (!before) await expect(dialog).not.toContainText("미지원");
      await shot(`${kind}-cost`);
    }
    if (!before) {
      // Same support override is consumed even for the other market. No market gate in the UI.
      stopSupported = !stopSupported;
      await page.goto(`${gateway}/trading/watch-bot`, { waitUntil: "networkidle" });
      await page.getByRole("button", { name: "새 작업", exact: true }).click();
      await page.getByRole("button", { name: /2\. 감시 종목/ }).click();
      await page.getByPlaceholder("국장·미장 종목명·코드 검색").fill(market === "kr" ? "005930" : "AAPL");
      await page.getByRole("button", { name: market === "kr" ? /삼성전자.*005930/ : /애플.*AAPL/ }).click();
      await page.getByRole("button", { name: /4\. 리스크/ }).click();
      await expect(page.getByText("증권사 보호 주문 사용", { exact: true })).toHaveCount(stopSupported ? 1 : 0);
      populated = true;
      await page.goto(`${gateway}/watch-live/watch-bot`, { waitUntil: "networkidle" });
      for (const title of ["기존 실전 작업 승인 방식", "작업 보유 수량 확인", "실주문 승인 대기"]) await expect(page.getByText(title, { exact: true })).toBeVisible();
      await shot("pending-live");
      failed = true;
      await page.reload({ waitUntil: "networkidle" });
      await expect(page.getByText(/작업 조회 실패|작업 목록.*불러/).first()).toBeVisible();
      failed = false;
    }
    await page.goto(`${gateway}/trading/markets/agents`, { waitUntil: "networkidle" });
    if (isMobile) await page.getByTestId("agents-runs-mobile-cards").getByText(market === "kr" ? "005930" : "AAPL", { exact: true }).first().click();
    else await page.getByRole("row", { name: new RegExp(market === "kr" ? "005930|삼성" : "AAPL|애플") }).first().click();
    await page.getByText("리서치 팀 결론", { exact: true }).scrollIntoViewIfNeeded();
    if (!before) {
      await expect(page.getByText("결론 Action: 매수 근거", { exact: true })).toBeVisible();
      await expect(page.getByText("Plan Reasoning: Hold", { exact: true })).toBeVisible();
    }
    await shot("reports");
    await page.goto(`${gateway}/trading/system/status`, { waitUntil: "networkidle" });
    if (!before) { await expect(page.getByLabel("서비스 상태", { exact: true }).getByText("거래 서비스", { exact: true })).toBeVisible(); await expect(page.getByText("연결 정보", { exact: true }).first()).toBeVisible(); }
    await shot("status");
    await page.goto(`${gateway}/trading/markets${market === "us" ? "/overseas-stock" : ""}`, { waitUntil: "networkidle" });
    await page.locator(`[data-desk-symbol='${market === "kr" ? "005930" : "AAPL"}']`).first().click();
    if (isMobile) await page.getByRole("button", { name: "더보기", exact: true }).click();
    await page.getByRole("button", { name: isMobile ? "정보" : "종목 정보", exact: true }).click();
    const news = page.getByText("화면 안에서 제목과 원문을 읽을 수 있는 긴 뉴스 제목입니다", { exact: true });
    await news.scrollIntoViewIfNeeded();
    const newsTable = news.locator("xpath=ancestor::table");
    if (!before && isMobile) {
      const source = newsTable.getByRole("link", { name: "원문 열기", exact: true });
      await source.evaluate(element => element.scrollIntoView({ block: "center", inline: "nearest" }));
      await source.click({ trial: true }); // actionability only; do not open an external article
    }
    measurements.push({ name: "news", box: await newsTable.boundingBox(), title: await news.boundingBox(), viewport: page.viewportSize() });
    if (!before && isMobile) {
      const box = (await newsTable.boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(0); expect(box.x + box.width).toBeLessThanOrEqual(394);
      const source = newsTable.getByRole("link", { name: "원문 열기", exact: true }).first();
      const sourceBox = (await source.boundingBox())!;
      expect(sourceBox.x + sourceBox.width).toBeLessThanOrEqual(394);
    }
    await shot("news");
    // Settings is reached on the same desktop desk path for both market inputs.
    if (!isMobile) {
      await page.getByRole("button", { name: "설정", exact: true }).last().click();
      if (!before) { await expect(page.getByText("주문 계좌를 바꿔도 차트와 시세는 그대로입니다.", { exact: false })).toBeVisible(); await expect(page.getByText("종목 목록", { exact: true })).toBeVisible(); }
      await shot("settings");
    }
    expect(blocked.filter(p => /order|preview|jobs|runs/.test(p))).toEqual([]);
    writeFileSync(path.join(artifacts, `${prefix}-observations.json`), JSON.stringify({ before, reads, blocked, measurements }, null, 2));
  });
}
