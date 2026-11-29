/** Candidate-owned server; provider IO is replayed by the existing offline fixture. */
import { test, expect } from "../support/n13-offline";
import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
const gateway = process.env.WEB_GATEWAY_URL!;
const output = process.env.N13_ARTIFACT_DIR!;
const before = process.env.WTS_US_PHASE === "before";
test.use({ video:"off",trace:"off",launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH} });
const hash = (letter: string) => letter.repeat(64);
const first = Date.parse("2026-09-09T13:30:00Z") / 1000;
const end = first + 6 * 60;
const date = "2026-09-09";
const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });

// 모바일은 목록에서 종목을 눌러 상세(차트)로 들어간다.
async function enterDesk(page: import("@playwright/test").Page, isMobile: boolean) {
  if (!isMobile) return;
  await page.locator("button[data-desk-symbol]").first().click();
  await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
}
function completion(session: "daytime" | "premarket" | "regular" | "after") {
  const complete = session === "regular";
  return { session, trading_date: date, window_start: first, window_end: end,
    first_trade_ts: complete ? first : null, reached_start: complete ? first : null,
    reached_end: complete ? first + 4 * 60 : null,
    pagination_complete: complete, session_start_reached: complete,
    supply_policy_clear: true, parsing_ok: true, complete,
    reason: complete ? "api_observed" : "session_not_started", api_authority_before: end,
    request_generation: end, provider_as_of: null, provider_as_of_reason: "provider_asof_unknown",
    completed_at: end, observed_one_minute_count: complete ? 2 : 0, verified_no_trade_count: 0 };
}

function chartResponse(limit: number) {
  const bars = [first, first + 3 * 60].map((ts, index) => ({
    ts, ts_end: ts + 60, local_date: "20260909", local_time: index ? "093300" : "093000",
    local_time_end: index ? "093400" : "093100", trading_date: date, session: "regular",
    o: index ? 102 : 99, h: index ? 105 : 102, l: index ? 101 : 98,
    c: index ? 103 : 100, v: index ? 11 : 7, amount: 1000, origin: "ls", finality: "final",
  }));
  const authority = { schema_version: 1, market: "us", exchange: "NAS", state: "open",
    reason: "verified_open", as_of: end, valid_until: end + 30, active_session: "regular",
    trading_date: date, session_start_ts: first, calendar_state: "confirmed_open", basis: "confirmed",
    slot_generation: hash("c"), calendar_generation: hash("d"), authority_generation: hash("e") };
  const observation = { contract: "uc2_api_observation_v1", request_generation: end,
    api_authority_before: end, provider_as_of: null, provider_as_of_reason: "provider_asof_unknown",
    completed_at: end, sessions: (["daytime", "premarket", "regular", "after"] as const).map(completion) };
  return {
    source: "uc5-synthetic", symbol: "AAPL", exchange: "NAS", exchcd: "82", period: "1m",
    timezone: "America/New_York", session: "all", session_counts: { regular: 2 },
    session_exact: true, bar_labeling: "interval_start", total_count: 2,
    truncated: false, stale: false, error: "", empty_reason: "", count: 2,
    current_bar_state: "present", current_bar_ts: bars.at(-1)?.ts,
    expected_bucket: date, state_as_of: new Date(end * 1000).toISOString(),
    retry_at: new Date((end + 600) * 1000).toISOString(), current_bar_source: "ls",
    trading_date: date, expected_source_axis: "regular", live_leg_outcome: "bars",
    live_leg_rows: 2, current_bar_finality: "final", cache: { expires_at: end + 600, client_ttl_sec: 30 },
    candles: bars, chart_observation: observation,
    desk_chart: {
      schema_version: 1, view: "desk_all_sessions_v1", state: "available", reason: "verified_aggregate",
      request: { symbol: "AAPL", exchange: "NAS", period: "1m", days: 1, to: null, limit,
        include_today: true, session: "all", view: "desk_all_sessions_v1" },
      request_generation: hash("a"), content_generation: null, as_of: end,
      valid_until: end + 30, retry_at: end + 30, authority, dispatch: "own",
      generations: { calendar: hash("d"), slot: hash("c"), source: "source-uc5", evidence: "evidence-uc5", policy: null },
      rows: [], range: null, windows: null,
      observed_rows: bars.map((bar, base_index) => ({ base_index, row_content_generation: hash("f"),
        ts: bar.ts, ts_end: bar.ts_end, market_session: "regular", attribution: "confirmed",
        reason: "raw_source_observation", native_verified: false, price_basis: "raw" })),
      confirmed_session_counts: { regular: 2 }, unconfirmed_count: 0,
      forming: null, api_observation: observation,
    },
  };
}


for (const timeframe of ["1m","3m","60m"]) test(`US cold ${timeframe}: budget → pending → retry`, async ({page,isMobile}) => {
  test.setTimeout(90_000);
  mkdirSync(output,{recursive:true});
  let selected=false, attempts=0, release=false;
  const requests:object[]=[];
  const auxiliaryReads:{url:string;phase:string}[]=[];
  await page.route("**/auth/status",r=>r.fulfill({json:{configured:true,authenticated:true,time_anchor:{anchor_id:"a".repeat(32),server_ms:Date.now()}}}));
  await page.route("**/api/markets/realtime/minute-candles/cancel",r=>r.fulfill({json:{state:"cancelled",gate_closed:true,core_ack:true}}));
  await page.route("**/api/markets/overseas/session-authority?*",r=>r.fulfill({json:chartResponse(3000).desk_chart.authority}));
  await page.route("**/api/markets/overseas/candles/*",async r=>{
    const u=new URL(r.request().url()); const period=u.searchParams.get("period")!;
    const f=chartResponse(Number(u.searchParams.get("limit")??3000));
    if(!period.endsWith("m"))return r.fulfill({json:{...f,period,candles:[],count:0,desk_chart:null,chart_observation:null}});
    // Only this controlled candle acquisition spends the synthetic pending response.
    // Independent today reads and explicit older-history pages must not steal it.
    const owned = u.searchParams.has("request_id") && !u.searchParams.has("to");
    if(!owned) auxiliaryReads.push({ url: u.pathname + u.search, phase: selected ? "selected" : "initial" });
    if(selected && owned){
      attempts++;requests.push({attempt:attempts,url:u.pathname+u.search});
      if(attempts===1)return r.fulfill(before ? {json:{candles:[],error:"조회 실패",empty_kind:"fetch_failed"}} : {status:202,json:{candles:[],error:"",empty_kind:"history_backfill",backfill_bars:2}});
      while(!release)await new Promise(resolve=>setTimeout(resolve,20));
    }
    return r.fulfill({json:{...f,period,desk_chart:{...f.desk_chart,request:{...f.desk_chart.request,period}}}});
  });
  await page.goto(gateway+"/trading/markets/overseas-stock");
  await enterDesk(page,isMobile);
  await page.locator('[data-desk-timeframe-option="D"]').click();
  await expect(page.locator('[data-desk-chart-timeframe="D"]')).toBeAttached();
  selected=true;
  await page.locator(`[data-desk-timeframe-option="${timeframe}"]`).click();
  const empty=page.locator('[data-desk-chart-empty]');
  if(before){
    await expect(empty).toContainText("실패");
    await page.waitForTimeout(1400);
    expect(attempts).toBe(1);
    await page.screenshot({path:path.join(output,`${timeframe}-before.png`)});
  }else{
    await expect(empty).toContainText("과거 봉 채우는 중");
    await expect(empty).not.toContainText("실패");
    await expect.poll(()=>attempts).toBe(2);
    await page.screenshot({path:path.join(output,`${timeframe}-pending.png`)});
    release=true;
    const chart=page.locator(`[data-desk-chart-code="AAPL"][data-desk-chart-timeframe="${timeframe}"]`);
    await expect(chart).not.toHaveAttribute("data-desk-chart-count","0");
    await expect(empty).toHaveCount(0);
    await page.screenshot({path:path.join(output,`${timeframe}-complete.png`)});
    writeFileSync(path.join(output,`${timeframe}-requests.json`), JSON.stringify({ requests, auxiliaryReads }, null, 2));
    expect(requests.every((q:any)=>q.url.includes("request_id=")&&q.url.includes("session=all"))).toBe(true);
    // D has no minute source and retains its existing full-day lookup. Once
    // this controlled acquisition supplies raw 1m, the auxiliary curve reuses
    // it; requiring another FIRSTWIN-limited query would require duplication.
    const expectedReads = ["/api/markets/overseas/candles/AAPL?period=1m&exchange=NAS&days=1&limit=20000&include_today=true&view=desk_all_sessions_v1&session=all"];
    await expect.poll(() => [...new Set(auxiliaryReads.map(read => read.url))].sort()).toEqual(expectedReads);
    await page.getByRole("button", {name:isMobile?"3분봉":"당일 3분봉",exact:true}).click();
    await expect(page.getByTestId("today-volume")).toHaveCount(2);

  }
  writeFileSync(path.join(output,`${timeframe}.json`),JSON.stringify({timeframe,phase:before?"before":"after",attempts,requests},null,2));
});

test("US pending stops at 60s; real failure stays a failure",async({page,isMobile})=>{
  test.skip(before,"candidate behavior");
  let attempts=0, fail=false;
  await page.clock.install();
  await page.route("**/auth/status",r=>r.fulfill({json:{configured:true,authenticated:true,time_anchor:{anchor_id:"a".repeat(32),server_ms:Date.now()}}}));
  await page.route("**/api/markets/realtime/minute-candles/cancel",r=>r.fulfill({json:{state:"cancelled",gate_closed:true,core_ack:true}}));
  await page.route("**/api/markets/overseas/candles/*",r=>{
    const u=new URL(r.request().url());if(!u.searchParams.has("request_id"))return r.fallback();
    attempts++;
    return r.fulfill(fail?{status:502,json:{error:"조회 실패",empty_kind:"query_failed",candles:[]}}:{status:202,json:{empty_kind:"history_backfill",candles:[]}});
  });
  await page.goto(gateway+"/trading/markets/overseas-stock");
  await enterDesk(page,isMobile);
  await page.locator('[data-desk-timeframe-option="60m"]').click();
  const empty=page.locator('[data-desk-chart-empty]');
  await expect(empty).toContainText("과거 봉 채우는 중");
  await page.clock.fastForward(61_000);
  await expect(empty).toContainText("60초");
  const stopped=attempts;await page.clock.fastForward(61_000);expect(attempts).toBe(stopped);
  await page.screenshot({path:path.join(output,"60s-stopped.png")});
  fail=true;await empty.getByRole("button",{name:"다시 시도",exact:true}).click();
  await expect(empty).toContainText("실패");
  await expect(empty).not.toContainText("채우는 중");
  await page.screenshot({path:path.join(output,"real-failure.png")});
  writeFileSync(path.join(output,"deadline.json"),JSON.stringify({stoppedAttempts:stopped,attempts},null,2));
});
