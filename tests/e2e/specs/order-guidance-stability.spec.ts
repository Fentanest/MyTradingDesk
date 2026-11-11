/** Background reads are mocked before navigation; no order submission. */
import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { brokerCapabilities } from "../support/broker-capabilities.generated";
import { test, expect, type Page } from "../support/authenticated";
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:19431";
const output = process.env.N13_ARTIFACT_DIR;
const phase = process.env.WTS_FLICKER_PHASE ?? "after";
type Notes = {reason:string; error:string; settings:string; consent:string};
type Entry = Notes & {ms:number};
type ObserverState = {log:Entry[];observer:MutationObserver;start:number};
const json = (body: unknown) => ({status:200,contentType:"application/json",body:JSON.stringify(body)});
test.use({serviceWorkers:"block", video:"off", launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH}});
async function fixture(page: Page, provider = "ls", market = "kr") {
  const f = { orderTypes: ["limit", "market"], capBrokers: [] as string[], reads: [] as {path:string;phase:string;at:number}[], phase: "success", tick: 0, types: { KRX: ["limit","market"], NXT: ["limit","market"] }, tradingDate: "20260904", scope: `${market}:scope-a`, revision: 1, allowed: ["KRX", "NXT"], calendar: "KnownOpen", membership: "Listed", quoteMode: "live", sends: [] as unknown[], previews: [] as unknown[], real: 0, api: new Set<string>(), mocked: new Set<string>() };
  await page.clock.setFixedTime(new Date("2026-09-04T14:00:00Z"));
  await page.addInitScript((provider) => { localStorage.setItem("execution-broker-provider", provider); localStorage.setItem("execution-account-profile", "prod"); }, provider);
  await page.routeWebSocket("**/*", (socket) => socket.close());
  page.on("request", (r) => { if (r.url().includes("/api/")) f.api.add(r.url()); });
  page.on("requestfinished", (r) => { if (r.url().includes("/api/") && !f.mocked.has(r.url())) f.real += 1; });
  await page.route("**/api/**", async (route) => {
    const request = route.request(); const url = new URL(request.url()); const path = url.pathname; f.mocked.add(request.url());
    f.reads.push({path, phase:f.phase, at:Date.now()});
    if (path === "/api/execution/live-orders") return route.fulfill(json({ enabled: true }));
    const broker = request.headers()["x-execution-broker"] ?? provider;
    const cap = { supported_order_types: f.orderTypes, broker, broker_capabilities: brokerCapabilities(broker), profile: "prod", stock_code: market === "us" ? "AAPL" : "005930", action: url.searchParams.get("action") || "BUY", routing_mode: broker === "ls" ? "explicit_exchange" : broker === "toss" ? "account_level" : "sor_supported", allowed_venues: f.allowed, venue_order_types: f.types, default_venue: f.membership === "Unknown" ? "" : f.allowed[0] || "", nxt_membership: f.membership, market_trading_date: f.tradingDate, confirmation_scope_id: f.scope, calendar_state: f.calendar, basis: "rule_projected", capability_revision: `${broker}:${f.revision}` };
    if (path.endsWith("/capability")) { f.capBrokers.push(broker); return route.fulfill(json(cap)); }
    if (path.endsWith("/preview")) { const body = request.postDataJSON(); f.previews.push(body); return route.fulfill(json({ capability: cap, capability_revision: `${cap.capability_revision}:${f.scope}:${JSON.stringify(body)}`, resolved_venue: body.requested_venue || "NXT", resolved_order_type_code: body.order_type === "market" ? "03" : "00", resolved_order_type_label: body.order_type === "market" ? "시장가" : "지정가", normalized_price: body.price, blocked: false })); }
    if (path.endsWith("/execute") || path.endsWith("/cancel") || (path.includes("/overseas-stock/order/") && request.method() === "POST")) { const body = request.postDataJSON(); f.sends.push(body); return route.fulfill(json({ status: "success", success: true, dry_run: !!body.dry_run, data: { order_id: "mock-order" }, message: "mock-only", logs: [] })); }
    if (path.endsWith("/overseas-stock/capabilities")) return route.fulfill(json({ broker, overseas: true, reservation: false, session: "regular", policy: { enabled: true, verification: "verified", note: "mock" }, sessions: {} }));
    if (path.endsWith("/markets/overseas/session-authority")) {
      const asOf = Math.floor(Date.parse("2026-09-04T14:00:00Z") / 1000);
      return route.fulfill(json({ schema_version: 1, market: "us", exchange: url.searchParams.get("exchange") ?? "NAS", state: "open", reason: "mock_regular", as_of: asOf, valid_until: asOf + 30, active_session: "regular", trading_date: "2026-09-04", session_start_ts: asOf - 60, calendar_state: "confirmed_open", basis: "confirmed", slot_generation: "a".repeat(64), calendar_generation: "b".repeat(64), authority_generation: "c".repeat(64) }));
    }
    if (path.endsWith("/symbols/overseas/search")) return route.fulfill(json({ items: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] }));
    if (path.endsWith("/watchlists/overseas")) return route.fulfill(json({ status: "success", data: { configured: true, market: "overseas", count: 1, entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] } }));
    if (path.endsWith("/inquire-psamount")) { await new Promise(r=>setTimeout(r,350)); if(f.phase === "failure") return route.fulfill({status:503,json:{message:"fixture failure"}}); return route.fulfill(json({ rt_cd: "0", output: { ovrs_ord_psbl_amt: "1000000", max_ord_psbl_qty: "100" } })); }
    if (path.endsWith("/auth/status")) return route.fulfill(json({ authenticated: true, mode: "prod", hts_id: "mock", cooldown_remaining: 0 }));
    if (path.endsWith("/execution/providers")) return route.fulfill(json({ providers: ["ls", "kis", "kiwoom", "toss"].map((id) => ({ provider: id, label: id, profiles: ["prod"], fill_kind: "native" })), default_provider: "ls", default_profile: "prod" }));
    if (path.endsWith("/watchlists/domestic")) return route.fulfill(json({ status: "success", data: { configured: true, market: "domestic", count: 1, entries: [{ code: "005930", name: "삼성전자", exchange: "kospi" }] } }));
    if (path.includes("/realtime/prices")) {
      if (f.quoteMode !== "live" && url.searchParams.get("include_stale") === "true") return route.fulfill(json({ source: "mock", market: "kr", quote_axis: "unified", quotes: [{ kind: "snapshot", market: "kr", symbol: "005930", quote_axis: "unified", price: 71300, source: f.quoteMode, price_date: "2026-09-03", quoted_at: f.quoteMode === "daily_close" ? null : "2026-09-03T06:29:59Z", observed_at: "2026-09-04T14:00:00Z", stale_reason: f.quoteMode === "daily_close" ? "official_daily_close" : "trading_day_elapsed", durable_at: f.quoteMode === "daily_close" ? null : "2026-09-03T06:30:00Z" }] }));
      return route.fulfill(json({ source: "mock", quotes: [{ code: market === "us" ? "AAPL" : "005930", price: market === "us" ? 200 + ++f.tick : 70000 + ++f.tick * 100, change: 100, change_pct: 0.2, open: 69900, high: 71000, low: 69500, acc_volume: 10000, trade_volume: 100, present: true, recv_ts: Date.now(), market: url.searchParams.get("market") || "UN", ...(market === "us" ? { session: "regular", session_code: "regular", date: "20260904", trade_time: "100000", tz: "America/New_York" } : {}) }] }));
    }
    if (path.includes("/buyable/")) { await new Promise(r=>setTimeout(r,350));
      if(f.phase === "failure") return route.fulfill({status:503,json:{message:"fixture failure"}});
      return route.fulfill(json({status:"success", data:{amount:10000000,quantity:100}, ...(f.phase === "stale" ? {stale:true,stale_reason:"fixture stale"}: {})})); }
    if (path.endsWith("/order/account")) return route.fulfill(json({ status: "success", data: { deposit: { deposit: 10000000, total_eval: 10000000, purchase_amount: 0, eval_amount: 0, profit_loss: 0 }, holdings: [{code:"005930",name:"삼성전자",quantity:10,orderable_qty:10,avg_price:60000,current_price:70000}], holdings_count: 1 } }));
    if (path.endsWith("/account/info")) return route.fulfill(json({ status: "success", data: { account_no: "1234567801", product_code: "01" } }));
    if (path.endsWith("/pending") || path.endsWith("/history")) return route.fulfill(json({ status: "success", data: { orders: [], total_count: 0 } }));
    if (path.includes("/stream") || path.includes("-stream")) return route.abort();
    return route.fulfill(json({ status: "success", data: {}, candles: [], orderbooks: [], items: [] }));
  }); return f;
}

for (const market of ["kr", "us"]) for (const combination of ["buy-limit-none", "buy-limit-confirm-excess", "buy-market-check", "sell-market-none"]) test(`${market}/${combination}: background refresh preserves order guidance without user input`, async ({page}) => {
  test.setTimeout(360000);

    const f = await fixture(page, "ls", market);
    await page.goto(`${gateway}/trading/markets${market === "us" ? "/overseas-stock" : ""}`, {waitUntil:"domcontentloaded"});
    await expect(page.locator(`[data-desk-selected-code="${market === "us" ? "AAPL" : "005930"}"]`)).toBeVisible();
    await expect(page.getByTestId("desk-submit-reason")).toHaveText("실전 주문 동의 또는 주문 점검을 선택해 주세요");
    if (combination.includes("market")) await page.getByRole("button",{name:"시장가",exact:true}).click();
    if (combination.startsWith("sell")) await page.getByRole("button",{name:"매도",exact:true}).click();
    if (combination.includes("confirm")) {
      await page.getByLabel("실전 주문 동의",{exact:false}).check();
      await page.getByPlaceholder("주문 수량").fill("101");
      await expect(page.getByTestId("desk-submit-reason")).toContainText("수량을 초과");
    }
    if (combination.includes("check")) await page.getByLabel("주문 점검 (전송 안 함)",{exact:false}).check();
    await page.waitForTimeout(1000);
    // Observe existing DOM regions rather than sampling only at request boundaries.
    await page.evaluate(() => {
      const root = document.querySelector('[data-testid="desk-submit-reason"]')!.parentElement!;
      const read = () => ({consent:root.querySelector('[data-testid="desk-live-consent"]')?.textContent ?? "", reason:root.querySelector('[data-testid="desk-submit-reason"]')?.textContent ?? "",
        error:[...root.querySelectorAll('.ds-row')].find(n=>n.textContent?.includes('다시 조회'))?.querySelector('.ds-ob-note')?.textContent ?? "",
        settings:[...root.querySelectorAll('*')].filter(n=>n.children.length===0 && n.textContent?.startsWith('실전 주문 설정')).map(n=>n.textContent).join('')});
      const log:Entry[] = [{ms:0, ...read()}]; const start = performance.now();
      const observer = new MutationObserver(()=>{ const value=read(); const prev=log.at(-1)!;
        if(JSON.stringify(value)!==JSON.stringify({reason:prev.reason,error:prev.error,settings:prev.settings,consent:prev.consent})) log.push({ms:performance.now()-start,...value}); });
      observer.observe(root,{subtree:true,childList:true,characterData:true});
      (window as unknown as {__flicker:ObserverState}).__flicker={log,observer,start};
    });
    // Persistent phases: an existing warning may clear on recovery, never on request start.
    const checkpoints:{scenario:string;disabled:boolean}[]=[];
    for (const scenario of ["success", market === "kr" ? "stale" : "failure", "failure", "success"]) {
      f.phase=scenario; await page.waitForTimeout(8500);
      checkpoints.push({scenario,disabled:await page.getByRole('button',{name:combination.includes('check')?'주문 점검':'주문 전송',exact:true}).isDisabled()});
    }
    const record = await page.evaluate(()=>{const v=(window as unknown as {__flicker:ObserverState}).__flicker;v.observer.disconnect();return {durationMs:performance.now()-v.start,log:v.log};});
    const transitions = (key:keyof Notes) => record.log.slice(1).filter((v,i)=>v[key]!==record.log[i][key]).length;
    const expectedErrors = combination.startsWith("sell") || (market === "kr" && combination.includes("market"))
      ? [""] : market === "kr" ? ["", "매수 가능 조회 지연", "매수 가능 수량 조회 실패", ""] : ["", "매수 가능 수량 조회 실패", ""];
    const errorSequence = record.log.map(v=>v.error).filter((v,i,values)=>i===0 || v!==values[i-1]);
    const result={market,combination,...record,extraErrorChanges:transitions('error')-(expectedErrors.length-1),consentChanges:transitions('consent'),reasonChanges:transitions('reason'),errorChanges:transitions('error'),settingsChanges:transitions('settings'),checkpoints,reads:f.reads,realRequests:f.real,sends:f.sends.length};
    if(output){mkdirSync(output,{recursive:true});writeFileSync(path.join(output,`${phase}-${market}-${combination}.json`),JSON.stringify(result,null,2));await page.screenshot({path:path.join(output,`${phase}-${market}-${combination}.png`)});}
    expect(record.durationMs).toBeGreaterThanOrEqual(30000);
    expect(f.real).toBe(0);expect(f.sends).toHaveLength(0);
    expect([...f.api].filter(url=>!f.mocked.has(url))).toEqual([]);
    expect(f.reads.filter(v=>v.path.endsWith('/capability')).length).toBeGreaterThanOrEqual(5);
    expect(f.reads.filter(v=>v.path.includes('/realtime/prices')).length).toBeGreaterThanOrEqual(5);
    if (combination.endsWith('none') || combination.endsWith('excess')) expect(checkpoints.every(v=>v.disabled)).toBe(true);
    if(phase === "after") { expect(result.consentChanges).toBe(0);expect(result.reasonChanges).toBe(0);expect(result.settingsChanges).toBe(0);
      expect(result.extraErrorChanges, "no warning disappears merely because another request starts").toBe(0);
      expect(errorSequence).toEqual(expectedErrors); }
    await page.unrouteAll({behavior:'wait'});
    await page.route('**/api/**', route=>route.abort());
});
