/** U7 existing offline desk routes: actual list/quote states and late responses.
 * Captures are inputs for Gemini visual review; assertions are not that review.
 */
import { test, expect } from "../support/n13-offline";
import type { Page } from "@playwright/test";
import path from "node:path";
const gateway=process.env.WEB_GATEWAY_URL??"http://127.0.0.1:18080";
const at=new Date("2026-09-04T14:00:00Z");
const entries=[{symbol:"AAPL",name:"Apple",exchange:"NAS"},{symbol:"IBM",name:"IBM Original",exchange:"NYS"}];
const quote=(code:string,price=123)=>({code,present:true,price,change_pct:2,tz:"America/New_York",date:"20260904",trade_time:"100000",session_code:"regular",recv_ts:at.getTime(),open:120,high:124,low:119,acc_volume:10});
async function installUsAuthority(page:Page,state:{mode:"regular"|"premarket",elapsed:number}){
 await page.route("**/api/markets/overseas/session-authority?*",route=>{
  const asOf=Math.floor((at.getTime()+state.elapsed)/1000);
  const exchange=new URL(route.request().url()).searchParams.get("exchange")??"NAS";
  return route.fulfill({status:200,contentType:"application/json",body:JSON.stringify({
   schema_version:1,market:"us",exchange,state:"open",reason:"fixture_open",as_of:asOf,valid_until:asOf+30,
   active_session:state.mode,trading_date:"2026-09-04",session_start_ts:at.getTime()/1000-(state.mode==="regular"?1800:21600),
   calendar_state:"confirmed_open",basis:"confirmed",slot_generation:"a".repeat(64),
   calendar_generation:"b".repeat(64),authority_generation:"c".repeat(64),
  })});
 });
}
const shot=async(page:Page,name:string,project:string)=>page.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!,`${project}-${name}.png`),fullPage:true});
async function back(page:Page,mobile:boolean){if(mobile)await page.getByRole("button",{name:"관심 종목으로 돌아가기"}).click();}

test("N13 U7 zero partial stale empty preserve list and selection",async({page,isMobile},info)=>{
 await page.clock.install({time:at});let mode:"zero"|"partial"="zero",stale=false,empty=false;
 const authority={mode:"regular" as const,elapsed:0};await installUsAuthority(page,authority);
 await page.route("**/api/markets/watchlists/overseas",r=>r.fulfill({status:stale?503:200,contentType:"application/json",body:JSON.stringify(stale?{message:"fixture list offline"}:{status:"success",data:{entries:empty?[]:entries}})}));
 await page.route("**/api/markets/realtime/prices?**",r=>r.fulfill({status:200,contentType:"application/json",body:JSON.stringify({quotes:mode==="zero"?[]:[quote("AAPL")]})}));
 await page.goto(`${gateway}/trading/markets/overseas-stock`,{waitUntil:"domcontentloaded"});
 await expect(page.locator("[data-desk-symbol]")).toHaveCount(2);await expect(page.locator('[data-desk-symbol="IBM"]')).toContainText("시세 없음");
 await expect(page.getByText("구독 종목 조회 실패",{exact:true})).toHaveCount(0);await shot(page,"u7-zero",info.project.name);
 mode="partial";authority.elapsed+=6000;await page.clock.fastForward(6000);await expect(page.locator('[data-desk-symbol="AAPL"]')).toContainText("123.00");await expect(page.locator('[data-desk-symbol="IBM"]')).toContainText("시세 없음");
 await page.locator('[data-desk-symbol="IBM"]').click();await expect(page.locator("[data-desk-selected-code]")).toHaveAttribute("data-desk-selected-code","IBM");await expect(page.locator("[data-desk-current-price]")).toHaveText("―");await shot(page,"u7-partial-selected",info.project.name);await back(page,Boolean(isMobile));
 stale=true;authority.elapsed+=300001;await page.clock.fastForward(300001);authority.elapsed+=6000;await page.clock.fastForward(6000);await expect(page.locator(".ds-sidebar")).toContainText("목록 조회 실패 · 이전 목록");await expect(page.locator("[data-desk-symbol]")).toHaveCount(2);await shot(page,"u7-stale",info.project.name);
 stale=false;empty=true;authority.elapsed+=6000;await page.clock.fastForward(6000);await expect(page.locator("[data-desk-symbol]")).toHaveCount(1);await expect(page.locator('[data-desk-symbol="IBM"]')).toBeVisible();await expect(page.locator('[data-desk-symbol="AAPL"]')).toHaveCount(0);
 if(!isMobile){await expect(page.locator("[data-desk-selected-code]")).toHaveAttribute("data-desk-selected-code","IBM");await expect(page.locator("[data-desk-current-price]")).toHaveText("―");}
});

test("N13 U7 initial list error and quote authentication failure are distinct",async({page,isMobile},info)=>{
 await page.clock.install({time:at});let listError=true;
 const authority={mode:"regular" as const,elapsed:0};await installUsAuthority(page,authority);
 await page.route("**/api/markets/watchlists/overseas",r=>r.fulfill({status:listError?401:200,contentType:"application/json",body:JSON.stringify(listError?{message:"fixture list unauthorized"}:{status:"success",data:{entries}})}));
 await page.route("**/api/markets/realtime/prices?**",r=>r.fulfill({status:401,contentType:"application/json",body:JSON.stringify({message:"fixture quote unauthorized"})}));
 await page.goto(`${gateway}/trading/markets/overseas-stock`,{waitUntil:"domcontentloaded"});await expect(page.locator(".ds-sidebar")).toContainText("목록 조회 실패");await expect(page.locator("[data-desk-symbol]")).toHaveCount(0);await shot(page,"u7-list-error",info.project.name);
 listError=false;authority.elapsed+=6000;await page.clock.fastForward(6000);await expect(page.locator("[data-desk-symbol]")).toHaveCount(2);await expect(page.locator(".ds-sidebar")).not.toContainText("목록 조회 실패");
 await page.locator('[data-desk-symbol="IBM"]').click();await expect(page.locator("[data-desk-current-price]")).toHaveText("―");await expect(page.getByText("시세 조회 실패",{exact:true}).first()).toBeVisible();await shot(page,"u7-quote-error",info.project.name);
});

test("N13 U7 late success and failure cannot overwrite a new symbol or session",async({page,isMobile},info)=>{
 await page.clock.install({time:at});let held=false,entered=0,released=0,status=200;let release!:()=>void;let gate=Promise.resolve();
 const authority:{mode:"regular"|"premarket",elapsed:number}={mode:"regular",elapsed:0};await installUsAuthority(page,authority);
 await page.route("**/api/markets/watchlists/overseas",r=>r.fulfill({status:200,contentType:"application/json",body:JSON.stringify({status:"success",data:{entries}})}));
 await page.route("**/api/markets/realtime/prices?**",async r=>{const delayed=held;if(delayed){entered++;await gate;}await r.fulfill({status:delayed?status:200,contentType:"application/json",body:JSON.stringify(delayed&&status!==200?{message:"late failure"}:{quotes:delayed?[quote("AAPL",999)]:[]})}).catch(e=>{if(!/closed|handled|abort|cancel/i.test(String(e)))throw e;});if(delayed)released++;});
 await page.goto(`${gateway}/trading/markets/overseas-stock`,{waitUntil:"domcontentloaded"});await expect(page.locator("[data-desk-symbol]")).toHaveCount(2);
 for(const lateStatus of [200,503]){
  status=lateStatus;held=true;gate=new Promise<void>(r=>{release=r;});const before=entered;authority.elapsed+=6000;await page.clock.fastForward(6000);await expect.poll(()=>entered).toBeGreaterThan(before);
  held=false;await page.locator('[data-desk-symbol="IBM"]').click();await expect(page.locator("[data-desk-selected-code]")).toHaveAttribute("data-desk-selected-code","IBM");
  authority.mode="premarket";authority.elapsed+=31000;await page.clock.fastForward(31000);await expect(page.locator("[data-desk-us-authority-state]")).toContainText("현재 프리마켓");const count=released;release();await expect.poll(()=>released).toBeGreaterThan(count);await expect(page.locator("[data-desk-current-price]")).toHaveText("―");await expect(page.getByText("999.00",{exact:false})).toHaveCount(0);await expect(page.getByText("late failure",{exact:false})).toHaveCount(0);
  authority.mode="regular";authority.elapsed+=31000;await page.clock.fastForward(31000);await expect(page.locator("[data-desk-us-authority-state]")).toContainText("현재 정규장");await back(page,Boolean(isMobile));
 }
 await shot(page,"u7-late-guard",info.project.name);
});

// Narrow row regression only: quote text must fit in its own rendered line,
// not merely exist in DOM behind an ellipsis. Full 6 state tests stay frozen.
test("N13 U7 narrow row readability partial and stale",async({page},info)=>{
 await page.clock.install({time:at});let stale=false;
 const authority={mode:"regular" as const,elapsed:0};await installUsAuthority(page,authority);
 await page.route("**/api/markets/watchlists/overseas",r=>r.fulfill({status:stale?503:200,contentType:"application/json",body:JSON.stringify(stale?{message:"fixture list offline"}:{status:"success",data:{entries}})}));
 await page.route("**/api/markets/realtime/prices?**",r=>r.fulfill({status:200,contentType:"application/json",body:JSON.stringify({quotes:[quote("AAPL")]})}));
 const readable=async(code:string,text:string)=>{
  const row=page.locator(`[data-desk-symbol="${code}"]`);const value=row.locator("[data-desk-list-value]");
  await expect(value).toHaveText(text);
  await expect.poll(()=>value.evaluate(el=>{
   const box=el.getBoundingClientRect();const parent=el.closest("button")!.getBoundingClientRect();const range=document.createRange();range.selectNodeContents(el);
   return [...range.getClientRects()].every(r=>r.left>=box.left-1&&r.right<=box.right+1&&r.top>=box.top-1&&r.bottom<=box.bottom+1&&r.left>=parent.left&&r.right<=parent.right)&&el.scrollWidth<=el.clientWidth+1;
  })).toBe(true);
 };
 await page.goto(`${gateway}/trading/markets/overseas-stock`,{waitUntil:"domcontentloaded"});
 await readable("AAPL","AAPL · 123.00");await readable("IBM","IBM · 시세 없음");
 await expect(page.locator('[data-desk-symbol="AAPL"]')).toContainText("+2.00%");await shot(page,"u7-readable-partial",info.project.name);
 stale=true;authority.elapsed+=306001;await page.clock.fastForward(306001);authority.elapsed+=6000;await page.clock.fastForward(6000);await expect(page.locator(".ds-sidebar")).toContainText("목록 조회 실패 · 이전 목록");
 await readable("AAPL","AAPL · 123.00");await readable("IBM","IBM · 시세 없음");await shot(page,"u7-readable-stale",info.project.name);
 // Same actual shared component and finite KR formatter, fixture-owned route.
 await page.unroute("**/api/markets/realtime/prices?**");await page.clock.setSystemTime(new Date("2026-09-04T01:00:00Z"));
 await page.goto(`${gateway}/trading/markets`,{waitUntil:"domcontentloaded"});await readable("005930","005930 · 80,000원");
});
