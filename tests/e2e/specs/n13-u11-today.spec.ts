/** U11 actual KR desk with retained Rust→Go fixture metadata. Network remains
 * loopback/fixture only; old history and old-server failures are independent. */
import { readFileSync } from "node:fs";
import path from "node:path";
import type { Page } from "@playwright/test";
import { test, expect } from "../support/n13-offline";

const gateway=process.env.WEB_GATEWAY_URL??"http://127.0.0.1:18080";
// Controlled minute reads need a server clock anchor, and aborted reads need a
// fixture-owned cancellation ACK. Keep both local to these offline scenarios.
test.beforeEach(async ({ page }) => {
  await page.route("**/auth/status", route => {
    if (new URL(route.request().url()).pathname !== "/auth/status") return route.fallback();
    return route.fulfill({ json: {
      configured: true, authenticated: true,
      time_anchor: { anchor_id: "a".repeat(32), server_ms: Date.now() },
    } });
  });
  await page.route("**/api/markets/realtime/minute-candles/cancel", route => route.fulfill({
    json: { state: "cancelled", gate_closed: true, core_ack: true },
  }));
});

function fixture(market:string, symbol="005930") {
  const file=path.resolve(__dirname, `../../../apps/open-trading-api/api-gateway-go/handlers/testdata/n13-u11-today-${market}.json`);
  const dto=JSON.parse(readFileSync(file,"utf8"));
  dto.symbol=symbol;
  dto.candles=dto.candles.map(({open,high,low,close,volume,...rest}:Record<string,unknown>)=>({...rest,o:open,h:high,l:low,c:close,v:volume}));
  dto.candles.splice(1,1);dto.candles[0].v=0;
  dto.coverage_status="partial";dto.window_status="partial";dto.day_final=false;dto.coverage.observed_count-=1;
  dto.coverage.missing_slots=[{ts:dto.expected_slots[1].ts,reason:"missing_required_source_slot"}];
  return dto;
}
async function open(page:Page,isMobile:boolean) {
  await page.goto(`${gateway}/trading/markets`,{waitUntil:"domcontentloaded"});
  if(isMobile){await page.locator("button[data-desk-symbol]").first().click();await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();}
  // The server-rendered tab is clickable before React has selected the first symbol.
  // Wait for that hydrated selection so the tab click is handled by the desk.
  if(!isMobile) await expect(page.locator('[data-desk-selected-code="005930"]')).toBeVisible();
  await page.getByRole("button",{name:isMobile?"3분봉":"당일 3분봉",exact:true}).click();
}
test("N13 U11 full epoch window and discontinuities",async({page,isMobile})=>{
 const queries:string[]=[];
 await page.route("**/api/markets/realtime/minute-candles/*",async(route)=>{
  const u=new URL(route.request().url());if(u.searchParams.get("window")!=="today"){await route.fallback();return;}
  queries.push(u.search);await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify(fixture(u.searchParams.get("market")!,u.pathname.split("/").pop()))});
 });
 await open(page,Boolean(isMobile));
 for(const theme of ["light","dark"]){
  await page.evaluate((theme)=>{localStorage.setItem("ds-theme",theme);window.dispatchEvent(new StorageEvent("storage",{key:"ds-theme",newValue:theme}));},theme);
  await expect(page.locator("html")).toHaveAttribute("data-theme",theme);
  await expect(page.getByText("거래량 가중평균(3분 종가)",{exact:false}).first()).toBeVisible();
  await expect(page.getByTestId("today-coverage-info")).toContainText("2026-09-04");
  await expect(page.getByText(/부분 기준|확인 불가|현재까지 확인/)).toHaveCount(0);
  await expect.poll(()=>page.getByTestId("today-line").count()).toBeGreaterThan(1);
  await expect(page.getByTestId("today-single").first()).toBeVisible();
  const geometry=await page.getByTestId("today-volume").evaluateAll((nodes)=>nodes.map((n)=>({left:(n as HTMLElement).style.left,height:(n as HTMLElement).style.height})));
  expect(geometry[0].left).toBe("0%");expect(geometry[0].height).toBe("0%");
  expect(queries.every((q)=>q.includes("period=3m")&&!q.includes("limit="))).toBeTruthy();
 }
});
test("N13 U11 stale response midnight and history isolation",async({page,isMobile})=>{
 let outage=false;let oldServer=false;let requests=0;
 await page.route("**/api/markets/realtime/minute-candles/*",async(route)=>{
  const u=new URL(route.request().url());if(u.searchParams.get("window")!=="today"){await route.fallback();return;}
  requests++;
  await route.fulfill({status:outage?502:200,contentType:"application/json",body:JSON.stringify(oldServer?{candles:[],period:"3m"}:fixture(u.searchParams.get("market")!,u.pathname.split("/").pop()))});
 });
 await open(page,Boolean(isMobile));await expect(page.getByTestId("today-single").first()).toBeVisible();
 outage=true;await page.evaluate(()=>window.dispatchEvent(new Event("online")));
 await expect(page.getByTestId("today-line")).toHaveCount(0);await expect(page.getByText(/전일종가/).first()).toContainText("―");
 outage=false;await page.evaluate(()=>window.dispatchEvent(new Event("online")));await expect(page.getByTestId("today-single").first()).toBeVisible();
 oldServer=true;await page.evaluate(()=>window.dispatchEvent(new Event("online")));await expect(page.getByTestId("today-line")).toHaveCount(0);
 await page.getByRole("button",{name:"기록 보기",exact:true}).click();await expect(page.getByRole("button",{name:"기록 종료",exact:true})).toBeVisible();
 expect(requests).toBeGreaterThanOrEqual(4);
});

// The server date advances at its own boundary even while the browser wall
// clock is fixed elsewhere. This exercises the actual runDomain timer/fence.
test("N13 U11 stale response midnight and history isolation — server boundary",async({page,isMobile})=>{
 await page.clock.install({time:new Date("2001-01-01T00:00:00Z")});
 // Keep the one-second server midnight deadline from expiring during navigation.
 await page.clock.pauseAt(new Date("2001-01-01T00:00:01Z"));
 let nextDay=false;let calls=0;
 await page.route("**/api/markets/realtime/minute-candles/*",async(route)=>{
  const u=new URL(route.request().url());if(u.searchParams.get("window")!=="today"){await route.fallback();return;}
  calls++;const dto=fixture(u.searchParams.get("market")!,u.pathname.split("/").pop());
  dto.as_of="2026-09-04T14:59:59Z";
  if(nextDay){dto.as_of="2026-09-04T15:00:00Z";dto.trading_date="2026-09-05";dto.calendar_state="Unknown";dto.calendar_basis=null;dto.calendar_proof=null;dto.candle_slot_contract_sha256=null;dto.calendar_axes=dto.calendar_axes.map((a:Record<string,unknown>)=>({...a,state:"Unknown",basis:null,proof_id:null,boundary_proof_id:null}));dto.window={start_ts:null,end_ts:null};dto.expected_slots=[];dto.source_slots=[];dto.execution_windows=[];dto.candles=[];dto.coverage={required_count:0,observed_count:0,missing_slots:[],rejected_rows:[]};dto.coverage_status="unavailable";dto.window_status="calendar_unavailable";dto.data_as_of=null;}
  await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify(dto)});
 });
 await open(page,Boolean(isMobile));
 // Let navigation/selection timers and animation frames run without crossing
 // the response's one-second server midnight boundary.
 await page.clock.runFor(50);
 await expect(page.getByTestId("today-coverage-info")).toContainText("2026-09-04");
 nextDay=true;await page.clock.fastForward(2000);
 await expect(page.getByTestId("today-coverage-info")).toContainText("2026-09-05");await expect(page.getByTestId("today-line")).toHaveCount(0);expect(calls).toBeGreaterThanOrEqual(2);
});


test("N13 U11 stale response midnight and history isolation — late axis success and error",async({page,isMobile})=>{
 let held=false;let pending:(()=>void)|undefined;let release:Promise<void>=Promise.resolve();let lateStatus=200;let finished=0;
 await page.route("**/api/markets/realtime/minute-candles/*",async(route)=>{
  const u=new URL(route.request().url());if(u.searchParams.get("window")!=="today"){await route.fallback();return;}
  const market=u.searchParams.get("market")!;
  const delayed=held&&market==="J";if(delayed){pending=()=>{};await release;}
  await route.fulfill({status:market==="J"?lateStatus:200,contentType:"application/json",body:JSON.stringify(fixture(market,u.pathname.split("/").pop()))}).catch((error)=>{if(!/handled|closed|cancel|abort/i.test(String(error)))throw error;});
  if(delayed)finished++;
 });
 await open(page,Boolean(isMobile));
 const select=async(label:string)=>{await page.getByRole(isMobile?"tab":"button",{name:label,exact:true}).click();};
 await select("NXT");await expect(page.getByTestId("today-volume")).toHaveCount(230);
 for(const status of [200,502]){
  lateStatus=status;held=true;pending=undefined;let unblock!:()=>void;release=new Promise<void>((resolve)=>{unblock=resolve;});
  await select("정규장");await expect.poll(()=>Boolean(pending)).toBeTruthy();
  await select("NXT");await expect(page.getByTestId("today-volume")).toHaveCount(230);
  const before=finished;held=false;unblock();
  await expect.poll(()=>finished).toBeGreaterThan(before);
  await expect(page.getByTestId("today-coverage-info")).toContainText("2026-09-04");
  await expect(page.getByTestId("today-volume")).toHaveCount(230);
 }
});

// N01: render the real empty-today panel from a server calendar-unavailable response.
test("WTS KRUS2 empty today cause", async ({ page, isMobile }, testInfo) => {
  await page.route("**/api/markets/realtime/minute-candles/*", async route => {
    const url = new URL(route.request().url());
    if (url.searchParams.get("window") !== "today") { await route.fallback(); return; }
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({
      source: "wts-calendar", venue: "krx", period: "3m", candles: [],
      as_of: "2026-11-05T01:00:00Z", trading_date: "2026-11-05",
      window: { start_ts: null, end_ts: null }, execution_windows: [],
      window_status: "calendar_unavailable", coverage_status: "unavailable",
      empty_reason: "거래일·거래 창 확인 불가", current_bar_state: "not_expected",
    }) });
  });
  await open(page, Boolean(isMobile));
  const expected = process.env.WTS_EMPTY_BASELINE === "1"
    ? "당일 3분봉 데이터가 없습니다."
    : "이 계열에 3분봉이 없습니다 — 시세를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.";
  await expect(page.getByText(expected, { exact: true })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath("empty-today.png"), fullPage: true });
});
