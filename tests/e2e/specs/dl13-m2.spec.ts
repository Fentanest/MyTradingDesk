import { createServer, type ServerResponse } from "node:http";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:13143";
const artifacts = process.env.N13_ARTIFACT_DIR ?? "/tmp/dl13-m2";
const json = (value: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(value) });
const records: Array<{ kind: string; market: string; code: string; id: number; event: "open" | "close" }> = [];

function quoteFrame(market: string, code: string) {
  const us = code === "AAPL";
  const price = us ? 252 : market === "NX" ? 82002 : market === "UN" ? 83003 : 81001;
  return { code, feed_mode: us ? "unified" : market === "NX" ? "nxt" : market === "UN" ? "unified" : "krx",
    price, change: us ? 2 : 1001, change_pct: 1.25, trade_volume: 7, acc_volume: 1007,
    open: price - 10, high: price + 20, low: price - 30, strength: us ? undefined : 113,
    trade_time: us ? "100000" : "130000", session_code: us ? "regular" : "regular",
    tz: us ? "America/New_York" : "Asia/Seoul", date: "20260924", recv_ts: Date.now(), present: true };
}

async function openSseMock() {
  let id = 0;
  const live = new Map<number, { kind: string; market: string; code: string; res: ServerResponse }>();
  const held = new Set<string>();
  const pending = new Map<string, Array<() => void>>();
  const server = createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://localhost");
    const kind = url.pathname.includes("orderbook") ? "orderbook" : "quote";
    const market = url.searchParams.get("market") ?? "US";
    const code = (url.searchParams.get("codes") ?? "005930").split(",")[0];
    const key = ++id;
    live.set(key, { kind, market, code, res });
    records.push({ kind, market, code, id: key, event: "open" });
    res.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-cache", Connection: "keep-alive", "Access-Control-Allow-Origin": "*" });
    res.write("retry: 60000\n\n");
    const publish = () => { if (res.destroyed) return;
      if (kind === "quote") res.write(`data: ${JSON.stringify(quoteFrame(market, code))}\n\n`);
      else {
      const price = market === "NX" ? 82002 : market === "UN" ? 83003 : 81001;
      res.write(`event: orderbook\ndata: ${JSON.stringify({ stock_code: code, ask_prices: [price + 10], ask_volumes: [17], bid_prices: [price - 10], bid_volumes: [23], total_ask_volume: 17, total_bid_volume: 23, hotime: "130000", recv_ts: Date.now(), present: true })}\n\n`);
      res.write(`event: tick\ndata: ${JSON.stringify(quoteFrame(market, code))}\n\n`);
      }
    };
    if (held.has(market)) pending.set(market, [...(pending.get(market) ?? []), publish]); else publish();
    res.on("close", () => { if (live.delete(key)) records.push({ kind, market, code, id: key, event: "close" }); });
  });
  await new Promise<void>(resolve => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  if (!address || typeof address === "string") throw Error("SSE mock listener unavailable");
  return {
    port: address.port,
    stats: () => ({ opened: records.filter(r => r.event === "open").length, closed: records.filter(r => r.event === "close").length, active: live.size,
      byKind: Object.fromEntries(["quote", "orderbook"].map(kind => [kind, [...live.values()].filter(x => x.kind === kind).length])) }),
    active: () => [...live.values()].map(x => ({ kind: x.kind, market: x.market, code: x.code })),
    hold: (market: string) => held.add(market),
    release: (market: string) => { held.delete(market); for (const publish of pending.get(market) ?? []) publish(); pending.delete(market); },
    close: async () => { for (const value of live.values()) value.res.end(); await new Promise<void>(resolve => server.close(() => resolve())); },
  };
}

const portfolio = {
  schema_version: 2, as_of: "2026-09-24T20:10:30Z", next_refresh_at: "2026-09-24T20:11:00Z", stale: false,
  holdings: [
    { broker: "kiwoom", broker_label: "키움증권", account_ref: "fixture_kr", market: "kr", symbol: "005930", name: "삼성전자", exchange: "", currency: "KRW", quantity: 10, average_price: 70000, current_price: 83003, evaluation_amount: 830030, profit_loss: 130030, unrealized_price_return_pct: 18.5757, return_unavailable: "" },
    { broker: "kis", broker_label: "한국투자증권", account_ref: "fixture_us", market: "us", symbol: "AAPL", name: "Apple", exchange: "NASD", currency: "USD", quantity: 2, average_price: 200, current_price: 252, evaluation_amount: 504, profit_loss: 104, unrealized_price_return_pct: 26, return_unavailable: "" },
  ],
  valuations: [
    { broker: "kiwoom", broker_label: "키움증권", account_ref: "fixture_kr", nav_krw: 1790000, status: "complete", holding_count: 1, return_adjustment: "adjusted" },
    { broker: "kis", broker_label: "한국투자증권", account_ref: "fixture_us", nav_krw: 691250, status: "complete", holding_count: 1, return_adjustment: "unadjusted" },
  ],
  twr: [{ broker: "kiwoom", account_ref: "fixture_kr", points: [] }, { broker: "kis", account_ref: "fixture_us", points: [] }],
  period_returns_pct: { one_day: null, one_month: null, ytd: null, all: null }, broker_errors: [],
};

// Use the repository's v3 wire fixtures so the quote-triggered projection,
// rather than the legacy v2 snapshot price, owns the displayed holding prices.
function projectedPortfolioFixtures() {
  const dir = path.resolve(__dirname, "../../../tests/fixtures/n13-stage3");
  const page = JSON.parse(readFileSync(path.join(dir, "page-v3.json"), "utf8"));
  const projection = JSON.parse(readFileSync(path.join(dir, "projection-v2.json"), "utf8"));
  const setNative = (native: Record<string, { amount?: string | null; value_pct?: string | null; status?: string }>, purchase: number, evaluation: number) => {
    native.purchase_amount.amount = String(purchase);
    native.display_purchase_amount.amount = String(purchase);
    native.evaluation_amount.amount = String(evaluation);
    native.gross_profit_loss.amount = String(evaluation - purchase);
    native.gross_return_pct.value_pct = purchase > 0 ? String(Math.round((evaluation / purchase - 1) * 10000) / 100) : null;
    native.gross_return_pct.status = purchase > 0 ? "available" : "unavailable";
  };
  const setTotals = (totals: Array<Record<string, unknown>>, krEvaluation: number, usEvaluation: number) => {
    setNative(totals[0] as Parameters<typeof setNative>[0], 700000, krEvaluation);
    setNative(totals[1] as Parameters<typeof setNative>[0], 400, usEvaluation);
  };
  const us = page.holdings[0];
  Object.assign(us, { account_ref: "fixture_us", broker: "kis", broker_label: "한국투자증권", symbol: "AAPL", quantity: 2, quantity_decimal: "2", average_price: 200, average_price_decimal: "200", current_price: 250, evaluation_amount: 500, profit_loss: 100 });
  us.broker_purchase_amount = "400";
  setNative(us.native, 400, 500);
  const kr = structuredClone(us);
  Object.assign(kr, { account_ref: "fixture_kr", broker: "kiwoom", broker_label: "키움증권", market: "kr", symbol: "005930", name: "삼성전자", exchange: "", currency: "KRW", quantity: 10, quantity_decimal: "10", average_price: 70000, average_price_decimal: "70000", current_price: 80000, evaluation_amount: 800000, profit_loss: 100000 });
  kr.broker_purchase_amount = "700000";
  setNative(kr.native, 700000, 800000);
  page.holdings = [kr, us];
  setTotals(page.native_currency_totals, 800000, 500);
  const usValuation = page.valuations[0];
  Object.assign(usValuation, { account_ref: "fixture_us", broker: "kis", broker_label: "한국투자증권", holding_count: 1 });
  setNative(usValuation.native_currency_totals[1], 400, 500);
  const krValuation = structuredClone(usValuation);
  Object.assign(krValuation, { account_ref: "fixture_kr", broker: "kiwoom", broker_label: "키움증권", holding_count: 1 });
  setNative(krValuation.native_currency_totals[0], 700000, 800000);
  setNative(krValuation.native_currency_totals[1], 0, 0);
  page.valuations = [krValuation, usValuation];
  page.twr = [{ broker: "kiwoom", account_ref: "fixture_kr", points: [] }, { broker: "kis", account_ref: "fixture_us", points: [] }];

  const usProjection = projection.projections[0];
  Object.assign(usProjection, { account_ref: "fixture_us", symbol: "AAPL", projection_price: "252", price_date: "2026-09-24", source: "ls_sse", axis: "regular", day_change_direction: "up", status: "available" });
  setNative(usProjection.native, 400, 504);
  const krProjection = structuredClone(usProjection);
  Object.assign(krProjection, { account_ref: "fixture_kr", broker: "kiwoom", market: "kr", symbol: "005930", projection_price: "83003", currency: "KRW", axis: "UN", price_date: "2026-09-24" });
  setNative(krProjection.native, 700000, 830030);
  projection.projections = [krProjection, usProjection];
  setTotals(projection.native_currency_totals, 830030, 504);
  projection.holding_generation = page.holding_generation;
  projection.valuation_generation = page.valuation_generation;
  projection.valuation_basis = "display";
  projection.next_revaluation_at = new Date(Date.now() + 120_000).toISOString();
  projection.recalc_identity = "dl13-fixture-projection";
  const usAccount = projection.account_valuations[0];
  usAccount.account_ref = "fixture_us";
  setNative(usAccount.native_currency_totals[1], 400, 504);
  const krAccount = structuredClone(usAccount);
  krAccount.account_ref = "fixture_kr";
  krAccount.broker = "kiwoom";
  setNative(krAccount.native_currency_totals[0], 700000, 830030);
  setNative(krAccount.native_currency_totals[1], 0, 0);
  projection.account_valuations = [krAccount, usAccount];
  return { page, projection };
}

test("M2-STATE: live connections survive rerender, clean across navigation, reconnect once on visibility, and scope portfolio KR/US", async ({ page }) => {
  mkdirSync(artifacts, { recursive: true });
  records.length = 0;
  const mock = await openSseMock();
  const table: Array<{ stage: string; opened: number; closed: number; active: number; streams: ReturnType<typeof mock.active> }> = [];
  const sample = (stage: string) => { const s = mock.stats(); table.push({ stage, opened: s.opened, closed: s.closed, active: s.active, streams: mock.active() }); };
  try {
    await page.route(/\/api\/markets\/realtime\/(?:stream|orderbook-stream)\?/, route => {
      const original = new URL(route.request().url());
      return route.continue({ url: `http://127.0.0.1:${mock.port}/${original.pathname.endsWith("orderbook-stream") ? "orderbook" : "quote"}${original.search}` });
    });
    await page.route("**/api/portfolio/**", route => route.fulfill(json(route.request().url().includes("public-performance")
      ? { schema_version: 2, as_of_date: "2026-09-24", status: "available", curve: [], period_returns_pct: portfolio.period_returns_pct }
      : { status: "success", tr_id: "DL13", data: portfolio, warnings: [] })));
    // /trading/system/status is only the stream-free stop below. Its two reads are
    // absent from the shared offline fixture, so own them as failed reads: whether
    // they fire before the next navigation depends on hydration timing.
    await page.route(/\/api\/(?:system\/status|markets\/realtime\/keys)(?:\?|$)/, route => route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ code: "service_unavailable", message: "fixture", details: null }) }));
    await page.route("**/api/markets/overseas/session-authority?*", route => {
      const now = Math.floor(Date.now() / 1000);
      return route.fulfill(json({ schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "fixture", as_of: now, valid_until: now + 30,
        active_session: "regular", trading_date: "2026-09-24", session_start_ts: now - 60, calendar_state: "confirmed_open", basis: "confirmed",
        slot_generation: "a".repeat(64), calendar_generation: "b".repeat(64), authority_generation: "c".repeat(64) }));
    });
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await expect.poll(() => mock.stats().byKind.quote).toBe(1);
    await expect.poll(() => mock.stats().byKind.orderbook).toBe(1);
    sample("kr-initial");
    const beforeRerender = mock.stats();
    await page.getByRole("button", { name: "설정", exact: true }).click();
    await page.getByRole("dialog", { name: "데스크 설정" }).getByRole("button", { name: "설정 닫기" }).last().click();
    await page.waitForTimeout(350);
    sample("kr-rerender");
    expect(mock.stats().opened).toBe(beforeRerender.opened);
    expect(mock.stats().active).toBe(beforeRerender.active);

    for (let i = 1; i <= 3; i++) {
      await page.getByRole("link", { name: "미국 주식 데스크" }).click();
      await expect(page.getByTestId("market-desk")).toHaveAttribute("data-market", "us");
      await expect.poll(() => mock.active().filter(x => x.kind === "quote" && x.code === "AAPL").length).toBe(1);
      sample(`trip-${i}-us`);
      await page.getByRole("link", { name: "국내 주식 데스크" }).click();
      await expect(page.getByTestId("market-desk")).toHaveAttribute("data-market", "kr");
      await expect.poll(() => mock.active().filter(x => x.kind === "quote" && x.code === "005930").length).toBe(1);
      sample(`trip-${i}-kr`);
    }
    await page.goto(`${gateway}/trading/system/status`, { waitUntil: "domcontentloaded" });
    await expect.poll(() => mock.stats().active).toBe(0);
    sample("after-three-roundtrips");

    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await expect.poll(() => mock.stats().active).toBe(2);
    await page.evaluate(() => {
      const w = window as typeof window & { __dl13Hidden: boolean };
      w.__dl13Hidden = false;
      Object.defineProperty(document, "visibilityState", { configurable: true, get: () => w.__dl13Hidden ? "hidden" : "visible" });
      w.__dl13Hidden = true;
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await expect.poll(() => mock.stats().active).toBe(0);
    sample("hidden");
    const beforeVisible = mock.stats().opened;
    await page.evaluate(() => { const w = window as typeof window & { __dl13Hidden: boolean }; w.__dl13Hidden = false; document.dispatchEvent(new Event("visibilitychange")); });
    await expect.poll(() => mock.stats().active).toBe(2);
    sample("visible");
    expect(mock.stats().opened - beforeVisible).toBe(2); // exactly one quote and one book

    await page.goto(`${gateway}/trading/portfolio`, { waitUntil: "domcontentloaded" });
    await expect(page.getByTestId("portfolio-holding-row")).toHaveCount(2);
    await expect.poll(() => mock.active().filter(x => x.kind === "quote").length).toBe(2);
    expect(mock.active().filter(x => x.kind === "quote").map(x => x.code).sort()).toEqual(["005930", "AAPL"]);
    sample("portfolio-kr-us");
    await page.goto(`${gateway}/trading/system/status`, { waitUntil: "domcontentloaded" });
    await expect.poll(() => mock.stats().active).toBe(0);
    sample("portfolio-cleanup");
  } finally {
    writeFileSync(path.join(artifacts, "dl13-m2-state.json"), JSON.stringify({ table, records }, null, 2));
    await mock.close();
  }
});

test("M2-VISUAL: populated KR session changes and portfolio values are captured with their fixtures", async ({ page, isMobile }) => {
  test.setTimeout(90_000);
  mkdirSync(artifacts, { recursive: true });
  records.length = 0;
  const mock = await openSseMock();
  const portfolioV3 = projectedPortfolioFixtures();
  const projectionRequests: unknown[] = [];
  const heldRest = new Set<string>();
  const restWaiters = new Map<string, Array<() => void>>();
  const waitRest = (market: string) => heldRest.has(market) ? new Promise<void>(resolve => restWaiters.set(market, [...(restWaiters.get(market) ?? []), resolve])) : Promise.resolve();
  const release = (market: string) => { heldRest.delete(market); for (const resolve of restWaiters.get(market) ?? []) resolve(); restWaiters.delete(market); mock.release(market); };
  const observations: Array<Record<string, unknown>> = [];
  const capture = async (label: string) => {
    const values = await page.evaluate(() => {
      const one = (q: string) => document.querySelector(q);
      const text = (q: string) => one(q)?.textContent?.replace(/\s+/g, " ").trim() ?? "";
      const cards = [...document.querySelectorAll(".ds-card")];
      const named = (name: string) => cards.find(el => el.querySelector(".ds-card-head")?.textContent?.trim().startsWith(name))?.textContent?.replace(/\s+/g, " ").trim() ?? "";
      return { selected: one("[data-desk-selected-code]")?.getAttribute("data-desk-selected-code"), price: text("[data-desk-current-price]"),
        tiles: text(".ds-grid-4"), ladder: named("호가"), ladderRows: document.querySelectorAll("[data-desk-best-ask-qty]").length,
        tape: named("체결"), spark: [...document.querySelectorAll("button[data-desk-symbol] svg[role=img]")].map(x => ({ label: x.getAttribute("aria-label"), paths: [...x.querySelectorAll("polyline")].map(line => line.getAttribute("points")) })),
        flow: text(".ds-stack"), orders: named("미체결내역"), authority: one("[data-desk-us-authority-state]")?.getAttribute("data-desk-us-authority-state"),
        portfolioRows: [...document.querySelectorAll('[data-testid="portfolio-holding-row"]')].map(x => x.textContent?.replace(/\s+/g, " ").trim()) };
    });
    const png = path.join(artifacts, `${label}.png`);
    await page.screenshot({ path: png, fullPage: true });
    if (/^kr-(J|NX|UN)-(empty|filled)$/.test(label)) {
      if (isMobile) await page.getByRole("button", { name: "체결", exact: true }).click();
      values.tape = await page.locator(".ds-card-head").filter({ hasText: "체결" }).first().locator("..").innerText();
      await page.locator(".ds-card-head").filter({ hasText: "체결" }).first().locator("..").screenshot({ path: path.join(artifacts, `${label}-tape.png`) });
      if (isMobile) {
        await page.getByRole("button", { name: "관심 종목으로 돌아가기", exact: true }).click();
        values.spark = await page.locator("button[data-desk-symbol] svg[role=img]").evaluateAll(nodes => nodes.map(x => ({ label: x.getAttribute("aria-label"), paths: [...x.querySelectorAll("polyline")].map(line => line.getAttribute("points")) })));
        await page.locator('button[data-desk-symbol="005930"]').click();
        await page.getByRole("button", { name: "호가", exact: true }).click();
      }
    }
    observations.push({ label, png, ...values, activeStreams: mock.active() });
    return values;
  };
  try {
    await page.route("**/api/auth/status", route => route.fulfill(json({ authenticated: true, mode: "prod", mode_display: "실전투자", hts_id: "dl13-fixture-user", can_switch_mode: false, cooldown_remaining: 0 })));
    await page.routeWebSocket("**/api/realtime?*", ws => { ws.onMessage(() => {}); });
    await page.route(/\/api\/markets\/realtime\/(?:stream|orderbook-stream)\?/, route => {
      const original = new URL(route.request().url());
      return route.continue({ url: `http://127.0.0.1:${mock.port}/${original.pathname.endsWith("orderbook-stream") ? "orderbook" : "quote"}${original.search}` });
    });
    await page.route("**/api/markets/realtime/prices?*", async route => {
      const url = new URL(route.request().url()); const market = url.searchParams.get("market") ?? "UN";
      if (url.searchParams.get("include_stale") === "true") return route.fulfill(json({ source: "dl13", market: "kr", quote_axis: market === "J" ? "regular" : market === "NX" ? "nxt" : "unified", quotes: [] }));
      await waitRest(market);
      const codes = (url.searchParams.get("codes") ?? "005930").split(",");
      return route.fulfill(json({ source: "dl13", quotes: codes.map(code => quoteFrame(market, code)) }));
    });
    await page.route("**/api/markets/realtime/orderbook?*", async route => {
      const url = new URL(route.request().url()); const market = url.searchParams.get("market") ?? "UN";
      await waitRest(market);
      const price = market === "NX" ? 82002 : market === "UN" ? 83003 : 81001;
      return route.fulfill(json({ source: "dl13", orderbooks: [{ stock_code: "005930", market, ask_prices: [price + 10], ask_volumes: [17], bid_prices: [price - 10], bid_volumes: [23], total_ask_volume: 17, total_bid_volume: 23, hotime: "130000", recv_ts: Date.now(), present: true }] }));
    });
    await page.route("**/api/markets/trends/today?*", route => {
      const url = new URL(route.request().url()); const market = url.searchParams.get("market") === "overseas" ? "overseas" : "domestic";
      const date = "2026-09-24"; const now = Math.floor(Date.now() / 1000);
      return route.fulfill(json({ status: "success", data: { market, session: url.searchParams.get("session") ?? undefined, date,
        series: [{ market, symbol: market === "domestic" ? "A005930" : "AAPL", date,
          points: [{ timestamp: now - 90, price: market === "domestic" ? 80000 : 248 }, { timestamp: now - 60, price: market === "domestic" ? 80100 : 249 }, { timestamp: now - 30, price: market === "domestic" ? 80200 : 250 }] }] } }));
    });
    await page.route("**/api/domestic-stock/quote/investor-flow/*", route => route.fulfill(json({ status: "success", data: {
      history: [{ date: "20260923", flows: [{ label: "개인", netQty: 12345 }, { label: "외국인", netQty: -3456 }, { label: "기관계", netQty: 789 }] },
        { date: "20260924", flows: [{ label: "개인", netQty: 12555 }, { label: "외국인", netQty: -3555 }, { label: "기관계", netQty: 999 }] }],
      member_snapshot: { buyers: [{ name: "합성증권", qty: 4100 }], sellers: [{ name: "검증증권", qty: 1200 }], foreign_net_qty: 2900, foreign_total_buy_qty: 4100, foreign_total_sell_qty: 1200 },
    } })));
    await page.route("**/api/markets/investor-time-trend?*", route => route.fulfill(json({ status: "success", data: {
      available: true, source: "kis", summary: { individual: 12300, foreign_total: -3500, institution_total: 900,
        securities: 0, invest_trust: 0, private_fund: 0, bank: 0, insurance: 0, merchant_bank: 0, pension_fund: 0, other_corp: 0, state_org: 0 },
      rows: [{ time: "130000", investors: { individual: 12300, foreign_total: -3500, institution_total: 900 } }],
    } })));
    await page.route("**/api/domestic-stock/order/account", route => route.fulfill(json({ status: "success", data: {
      deposit: { deposit: 1234567, total_eval: 2345678, purchase_amount: 1000000, eval_amount: 1111111, profit_loss: 111111 },
      holdings: [{ stock_code: "005930", stock_name: "삼성전자", quantity: 10, avg_price: 70000, current_price: 81001, eval_amount: 810010, profit_loss: 110010, profit_rate: 15.72 }], holdings_count: 1 } })));
    await page.route("**/api/domestic-stock/account/info", route => route.fulfill(json({ status: "success", data: { provider_display: "합성 KIS", account_no_full: "fixture-account", prod_code: "01" } })));
    const pending = ["DL13-1", "DL13-2"].map((order_no, index) => ({ order_no, stock_code: "005930", stock_name: "삼성전자", order_type: "매수", order_qty: index + 1, order_price: 81000, filled_qty: 0, unfilled_qty: index + 1, order_time: "130000" }));
    await page.route("**/api/domestic-stock/order/pending", route => route.fulfill(json({ status: "success", data: { orders: pending, total_count: 2 } })));
    await page.route("**/api/domestic-stock/order/history?*", route => route.fulfill(json({ status: "success", data: { orders: [] } })));
    await page.route("**/api/portfolio/**", route => route.fulfill(json(route.request().url().includes("public-performance")
      ? { schema_version: 2, as_of_date: "2026-09-24", status: "available", curve: [], period_returns_pct: portfolio.period_returns_pct }
      : { status: "success", tr_id: "DL13", data: portfolioV3.page, warnings: [] })));
    await page.route("**/api/portfolio/projection", route => {
      projectionRequests.push(route.request().postDataJSON());
      return route.fulfill(json({ status: "success", tr_id: "DL13", data: portfolioV3.projection, warnings: [] }));
    });
    await page.route("**/api/markets/overseas/session-authority?*", route => {
      const now = Math.floor(Date.now() / 1000);
      return route.fulfill(json({ schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "fixture", as_of: now, valid_until: now + 30,
        active_session: "regular", trading_date: "2026-09-24", session_start_ts: now - 60, calendar_state: "confirmed_open", basis: "confirmed",
        slot_generation: "a".repeat(64), calendar_generation: "b".repeat(64), authority_generation: "c".repeat(64) }));
    });

    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await expect(page.getByTestId("market-desk")).toBeVisible();
    if (isMobile) {
      await page.locator('button[data-desk-symbol="005930"]').click();
      await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
      await page.getByRole("button", { name: "호가", exact: true }).click();
    } else await expect(page.locator('[data-desk-selected-code="005930"]')).toBeVisible();
    await expect.poll(() => mock.stats().active).toBeGreaterThan(0);
    const stages: Array<[string, string, number]> = [["J", "정규장", 81001], ["NX", "NXT", 82002], ["UN", "통합", 83003]];
    for (const [market, button, price] of stages) {
      heldRest.add(market); mock.hold(market);
      await page.getByRole(isMobile ? "tab" : "button", { name: button, exact: true }).click();
      await expect.poll(() => mock.active().some(x => x.market === market)).toBe(true);
      const empty = await capture(`kr-${market}-empty`);
      expect(empty.price).toBe("―");
      expect(empty.ladderRows).toBe(0);
      expect(String(empty.tiles)).not.toMatch(/\d/);
      expect(String(empty.tape)).not.toMatch(/\d{1,3},\d{3}/);
      release(market);
      await expect(page.locator("[data-desk-current-price]").first()).toContainText(price.toLocaleString("ko-KR"));
      await expect.poll(() => page.locator("[data-desk-best-ask-qty]").count()).toBeGreaterThan(0);
      if (isMobile) await page.getByRole("button", { name: "체결", exact: true }).click();
      await expect.poll(() => page.evaluate(() => [...document.querySelectorAll(".ds-card")].find(el => el.querySelector(".ds-card-head")?.textContent?.trim() === "체결")?.querySelector("tbody")?.textContent ?? "")).toContain(price.toLocaleString("ko-KR"));
      if (isMobile) await page.getByRole("button", { name: "호가", exact: true }).click();
      await capture(`kr-${market}-filled`);
    }
    const filledSparks = observations.filter(row => /^kr-(J|NX|UN)-filled$/.test(String(row.label)))
      .map(row => JSON.stringify(row.spark));
    expect(filledSparks).toHaveLength(3);
    expect(filledSparks[0]).not.toBe("[]");
    expect(new Set(filledSparks).size).toBe(1);
    if (isMobile) await page.getByRole("button", { name: "더보기", exact: true }).click();
    await page.getByRole("button", { name: "종목수급", exact: true }).click();
    const flowRow = page.getByRole("cell", { name: "+12,555" }).locator("..");
    await expect(flowRow).toContainText("-3,555");
    await expect(flowRow).toContainText("+999");
    await capture("kr-flow");
    await flowRow.screenshot({ path: path.join(artifacts, "kr-flow-values.png") });
    if (isMobile) await page.getByRole("button", { name: "더보기", exact: true }).click();
    await page.getByRole("button", { name: "계좌", exact: true }).click();
    await expect(page.getByText("1,234,567").first()).toBeVisible();
    await capture("kr-account-orders");
    if (isMobile) await page.getByRole("button", { name: "주문", exact: true }).click();
    await expect(page.getByText("2건", { exact: true }).first()).toBeVisible();
    await expect(page.getByText("체결통보 연결됨")).toBeVisible();
    await page.locator(".ds-card-head").filter({ hasText: "미체결내역" }).locator("..").screenshot({ path: path.join(artifacts, "kr-orders-badge.png") });
    if (isMobile) await page.getByRole("button", { name: "체결", exact: true }).click();
    await page.locator(".ds-card-head").filter({ hasText: "체결" }).first().locator("..").screenshot({ path: path.join(artifacts, "kr-tape.png") });
    if (isMobile) await page.getByRole("button", { name: "관심 종목으로 돌아가기", exact: true }).click();
    await page.locator('button[data-desk-symbol="005930"]').screenshot({ path: path.join(artifacts, "kr-spark.png") });

    await page.goto(`${gateway}/trading/portfolio`, { waitUntil: "domcontentloaded" });
    await expect(page.getByTestId("portfolio-holding-row")).toHaveCount(2);
    await expect.poll(() => mock.active().filter(x => x.kind === "quote").length).toBe(2);
    await expect(page.getByTestId("portfolio-holding-row").first()).toContainText("83,003원");
    await expect(page.getByTestId("portfolio-holding-row").last()).toContainText("252.00 USD");
    await capture("portfolio-kr-us");
    await page.getByTestId("portfolio-holdings-table").screenshot({ path: path.join(artifacts, "portfolio-two-stream-values.png") });
    expect(projectionRequests.length).toBeGreaterThan(0);
  } finally {
    for (const market of ["J", "NX", "UN"]) release(market);
    writeFileSync(path.join(artifacts, "dl13-m2-visual.json"), JSON.stringify({ observations, records, projectionRequests, fixture: { J: 81001, NX: 82002, UN: 83003, foreignNetQty: -3555, accountCash: 1234567, pendingOrders: 2, noticeConnected: true, portfolio: { kr: 83003, us: 252 } } }, null, 2));
    await mock.close();
  }
});
