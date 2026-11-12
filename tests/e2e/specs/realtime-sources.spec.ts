import { writeFileSync } from "node:fs";
import { expect, test } from "../support/n13-offline";

test.use({ video: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";

test("realtime sources 1: US orderbook pushes change prices with zero REST, disconnect labels fallback and recovers", async ({ page }, testInfo) => {
  test.setTimeout(90_000);
  await page.route("**/api/markets/overseas/session-authority?**", route => {
    const now = Math.floor(Date.now() / 1000);
    return route.fulfill({ json: { schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "session_open", as_of: now, valid_until: now + 25, active_session: "regular", trading_date: "2026-11-12", session_start_ts: now - 100, calendar_state: "confirmed_open", basis: "confirmed", slot_generation: "a".repeat(64), calendar_generation: "a".repeat(64), authority_generation: "a".repeat(64) } });
  });
  await page.route("**/api/execution/live-orders", route => route.fulfill({ json: { enabled: false } }));
  await page.route("**/api/markets/realtime/minute-candles/cancel", route => route.fulfill({ json: { cancelled: true } }));
  let polls = 0;
  await page.route("**/api/markets/realtime/orderbook?**", async route => {
    polls++;
    const observed = await page.evaluate(() => (window as unknown as {realtimeBookControl:{down:boolean;cache:{price:number;clock:string}}}).realtimeBookControl);
    const px = observed.down ? 254 : observed.cache.price;
    const clock = observed.down ? "03" : observed.cache.clock;
    return route.fulfill({ json: { market: "us", quote_axis: "regular", orderbooks: [{ stock_code: "AAPL", present: true, quote_axis: "regular", price_date: "2026-11-12", quoted_at: `2026-11-12T15:00:${clock}Z`, source: "feed_snapshot", ask_prices: [px], ask_volumes: [observed.down ? 9 : 7], bid_prices: [250], bid_volumes: [6] }] } });
  });
  await page.addInitScript(() => {
    type Control = { price: number; down: boolean; cache: {price:number;clock:string} };
    const control: Control = { price: 251, down: false, cache: {price:251,clock:"02"} };
    Object.assign(window, { realtimeBookControl: control });
    class Source {
      static CLOSED = 2;
      readyState = 1;
      onerror: (() => void) | null = null;
      private handlers = new Map<string, (e: MessageEvent) => void>();
      private timer: number | null = null;
      constructor(readonly url: string) {
        if (!url.includes("orderbook-stream") || !url.includes("market=us")) return;
        this.timer = window.setInterval(() => {
          if (control.down) { this.onerror?.(); return; }
          control.cache = {price:control.price,clock:control.price === 253 ? "04" : "02"};
          const session = new URL(url, location.href).searchParams.get("session");
          this.handlers.get("orderbook")?.(new MessageEvent("orderbook", { data: JSON.stringify({ stock_code: "AAPL", market: "us-nasdaq", session_code: session, date: "20261112", hotime: control.price === 253 ? "100004" : "100002", tz: "America/New_York", ask_prices: [control.price], ask_volumes: [7], bid_prices: [250], bid_volumes: [6], total_ask_volume: 7, total_bid_volume: 6 }) }));
        }, 300);
      }
      addEventListener(name: string, fn: (e: MessageEvent) => void) { this.handlers.set(name, fn); }
      close() { if (this.timer != null) clearInterval(this.timer); this.readyState = 2; }
    }
    Object.defineProperty(window, "EventSource", { configurable: true, value: Source });
  });
  const observations: unknown[] = [];
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  await expect(page.locator('[data-desk-orderbook-source="stream"]')).toBeVisible();
  await expect(page.locator(".ds-ob-price").filter({ hasText: "251.00" }).first()).toBeVisible();
  const before = polls;
  await page.evaluate(() => { (window as unknown as { realtimeBookControl: { price: number } }).realtimeBookControl.price = 252; });
  await expect(page.locator(".ds-ob-price").filter({ hasText: "252.00" }).first()).toBeVisible();
  await page.waitForTimeout(5200);
  expect(polls - before).toBe(0);
  observations.push({ at: Date.now(), price: 252, requests: polls - before, label: await page.locator('[data-desk-orderbook-source="stream"]').textContent(), sourceTime: await page.locator(".ds-card-head").filter({ hasText: /^호가/ }).textContent() });
  await page.evaluate(() => { (window as unknown as { realtimeBookControl: { down: boolean } }).realtimeBookControl.down = true; });
  await expect(page.locator('[data-desk-orderbook-source="rest-fallback"]')).toContainText("보조 조회");
  await expect(page.locator(".ds-ob-price").filter({ hasText: "254.00" }).first()).toBeVisible();
  await expect(page.locator(".ds-card-head").filter({ hasText: /^호가/ })).toContainText("ET");
  observations.push({ at: Date.now(), price: 254, label: await page.locator('[data-desk-orderbook-source="rest-fallback"]').textContent(), sourceTime: await page.locator(".ds-card-head").filter({ hasText: /^호가/ }).textContent() });
  await page.evaluate(() => { Object.assign((window as unknown as { realtimeBookControl: object }).realtimeBookControl, { down: false, price: 253 }); });
  await expect(page.locator('[data-desk-orderbook-source="stream"]')).toBeVisible();
  await expect(page.locator(".ds-ob-price").filter({ hasText: "253.00" }).first()).toBeVisible();
  observations.push({ at: Date.now(), price: 253, label: await page.locator('[data-desk-orderbook-source="stream"]').textContent(), sourceTime: await page.locator(".ds-card-head").filter({ hasText: /^호가/ }).textContent() });
  writeFileSync(testInfo.outputPath("time-price-label.json"), JSON.stringify(observations, null, 2));
  await testInfo.attach("time-price-label", { body: JSON.stringify(observations, null, 2), contentType: "application/json" });
  await page.screenshot({ path: testInfo.outputPath("us-orderbook.png") });
});


for(const market of ["kr","us"] as const)test(`R1 heartbeat-only ${market}: stalled data resumes fallback and label changes stay zero`,async({page},info)=>{
 test.setTimeout(90_000);
 const code=market==="kr"?"005930":"AAPL",axis=market==="kr"?"unified":"regular";
 if(market==="us")await page.route("**/api/markets/overseas/session-authority?**",route=>{
  const now=Math.floor(Date.now()/1000);return route.fulfill({json:{schema_version:1,market:"us",exchange:"NAS",state:"open",reason:"session_open",as_of:now,valid_until:now+25,active_session:"regular",trading_date:"2026-11-12",session_start_ts:now-100,calendar_state:"confirmed_open",basis:"confirmed",slot_generation:"a".repeat(64),calendar_generation:"a".repeat(64),authority_generation:"a".repeat(64)}});
 });
 await page.route("**/api/execution/live-orders",route=>route.fulfill({json:{enabled:false}}));
 await page.route("**/api/markets/realtime/minute-candles/cancel",route=>route.fulfill({json:{cancelled:true}}));
 let polls=0;
 await page.route("**/api/markets/realtime/orderbook?**",route=>{
  polls++;return route.fulfill({json:{market,quote_axis:axis,orderbooks:[{stock_code:code,present:true,quote_axis:axis,price_date:"2026-11-12",quoted_at:market==="kr"?"2026-11-12T00:00:02Z":"2026-11-12T15:00:02Z",source:"feed_snapshot",ask_prices:[market==="kr"?72300:254],ask_volumes:[9],bid_prices:[market==="kr"?72200:250],bid_volumes:[6]}]}});
 });
 await page.addInitScript(({market,code})=>{
  const wire={silent:false,frames:0,heartbeats:0,labels:[] as string[],changes:0,last:""};Object.assign(window,{r1BookWire:wire});
  class Source{
   static CLOSED=2;readyState=1;onerror:(()=>void)|null=null;private handlers=new Map<string,(e:MessageEvent)=>void>();private timer:number|null=null;
   constructor(url:string){if(!url.includes("orderbook-stream"))return;
    this.timer=window.setInterval(()=>{
     wire.heartbeats++;this.handlers.get("hb")?.(new MessageEvent("hb",{data:"{}"}));
     if(wire.silent)return;wire.frames++;
     this.handlers.get("orderbook")?.(new MessageEvent("orderbook",{data:JSON.stringify({stock_code:code,session_code:"regular",date:"20261112",hotime:market==="kr"?"090002":"100002",tz:market==="kr"?"Asia/Seoul":"America/New_York",ask_prices:[market==="kr"?72500:251],ask_volumes:[7],bid_prices:[market==="kr"?72400:250],bid_volumes:[6],total_ask_volume:7,total_bid_volume:6})}));
    },400);
   }
   addEventListener(name:string,fn:(e:MessageEvent)=>void){this.handlers.set(name,fn)}
   close(){if(this.timer!=null)clearInterval(this.timer);this.readyState=2}
  }
  Object.defineProperty(window,"EventSource",{configurable:true,value:Source});
 },{market,code});
 await page.goto(`${gateway}/trading/markets${market==="us"?"/overseas-stock":""}`,{waitUntil:"domcontentloaded"});
 await expect(page.locator('[data-desk-orderbook-source="stream"]')).toHaveText("실시간");
 const beforeQuiet=polls;
 await page.evaluate(()=>{(window as unknown as {r1BookWire:{silent:boolean}}).r1BookWire.silent=true});
 await expect(page.locator('[data-desk-orderbook-source="stalled"]')).toHaveText("호가 수신 멎음 · 보조 조회",{timeout:3500});
 await expect.poll(()=>polls-beforeQuiet,{timeout:3500}).toBeGreaterThan(0);
 const first=await page.evaluate(()=>{
  const w=(window as unknown as {r1BookWire:{frames:number;heartbeats:number;labels:string[];changes:number;last:string}}).r1BookWire;
  w.last=document.querySelector('[data-desk-orderbook-source]')?.textContent??"";w.labels=[w.last];
  new MutationObserver(()=>{const text=document.querySelector('[data-desk-orderbook-source]')?.textContent??"";if(text&&text!==w.last){w.changes++;w.last=text;w.labels.push(text)}}).observe(document.body,{subtree:true,childList:true,characterData:true});
  return {frames:w.frames,heartbeats:w.heartbeats};
 });
 const before=polls;await page.waitForTimeout(9000);
 const after=await page.evaluate(()=>{const w=(window as unknown as {r1BookWire:{frames:number;heartbeats:number;labels:string[];changes:number}}).r1BookWire;return{frames:w.frames,heartbeats:w.heartbeats,labels:w.labels,changes:w.changes}});
 expect(after.frames-first.frames).toBe(0);expect(after.heartbeats-first.heartbeats).toBeGreaterThan(5);
 expect(polls-before).toBeGreaterThanOrEqual(2);expect(after.changes).toBe(0);
 const head=page.locator(".ds-card-head").filter({hasText:/^호가/});await expect(head).toContainText(market==="kr"?"09:00:02 KST":"10:00:02 ET");
 writeFileSync(info.outputPath(`${market}-heartbeat-only.json`),JSON.stringify({market,beforeQuiet,pollsBefore:before,pollsAfter:polls,first,after,head:await head.textContent()},null,2));
 await page.screenshot({path:info.outputPath(`${market}-heartbeat-only.png`)});
});


for(const market of ["kr","us"] as const)test(`R2 rare 30s ${market}: 60 real seconds have zero badge transitions`,async({page},info)=>{
 test.setTimeout(100_000);
 const code=market==="kr"?"005930":"AAPL",axis=market==="kr"?"unified":"regular";
 if(market==="us")await page.route("**/api/markets/overseas/session-authority?**",route=>{
  const now=Math.floor(Date.now()/1000);return route.fulfill({json:{schema_version:1,market:"us",exchange:"NAS",state:"open",reason:"session_open",as_of:now,valid_until:now+25,active_session:"regular",trading_date:"2026-11-12",session_start_ts:now-100,calendar_state:"confirmed_open",basis:"confirmed",slot_generation:"a".repeat(64),calendar_generation:"a".repeat(64),authority_generation:"a".repeat(64)}});
 });
 await page.route("**/api/execution/live-orders",route=>route.fulfill({json:{enabled:false}}));
 await page.route("**/api/markets/realtime/minute-candles/cancel",route=>route.fulfill({json:{cancelled:true}}));
 await page.addInitScript(({market,code})=>{
  const control={sequence:0,connections:0,frames:0,heartbeats:0,changes:0,last:"",samples:[] as unknown[]};Object.assign(window,{r2Book:control});
  class Source{
   static CLOSED=2;readyState=1;private handlers=new Map<string,(e:MessageEvent)=>void>();private timers:number[]=[];private first:number|null=null;
   constructor(url:string){if(!url.includes("orderbook-stream"))return;control.connections++;
    const emit=()=>{const base=market==="kr"?72400:250,step=market==="kr"?100:1;const time=new Date(Date.UTC(2026,10,12,market==="kr"?9:10,0,control.sequence*30)).toISOString().slice(11,19).replaceAll(":","");control.frames++;
     this.handlers.get("orderbook")?.(new MessageEvent("orderbook",{data:JSON.stringify({stock_code:code,session_code:"regular",date:"20261112",hotime:time,tz:market==="kr"?"Asia/Seoul":"America/New_York",recv_ts:Date.parse(market==="kr"?"2026-11-12T00:00:00Z":"2026-11-12T15:00:00Z")+control.sequence*30000,ask_prices:[base+step*(control.sequence+1)],ask_volumes:[7],bid_prices:[base+step*control.sequence],bid_volumes:[6],total_ask_volume:7,total_bid_volume:6})}));};
    this.first=window.setTimeout(emit,50);this.timers.push(window.setInterval(()=>{control.sequence++;emit()},30000));
    this.timers.push(window.setInterval(()=>{control.heartbeats++;this.handlers.get("hb")?.(new MessageEvent("hb",{data:"{}"}))},5000));
   }
   addEventListener(name:string,fn:(e:MessageEvent)=>void){this.handlers.set(name,fn)}
   close(){this.timers.forEach(clearInterval);if(this.first!=null)clearTimeout(this.first);this.readyState=2}
  }
  Object.defineProperty(window,"EventSource",{configurable:true,value:Source});
 },{market,code});
 let requests=0;
 await page.route("**/api/markets/realtime/orderbook?**",async route=>{
  requests++;
  const seq=await page.evaluate(()=>(window as unknown as {r2Book:{sequence:number}}).r2Book.sequence);
  const base=market==="kr"?72400:250,step=market==="kr"?100:1;
  const at=Date.parse(market==="kr"?"2026-11-12T00:00:00Z":"2026-11-12T15:00:00Z")+seq*30000;
  await route.fulfill({json:{market,quote_axis:axis,orderbooks:[{stock_code:code,present:true,quote_axis:axis,price_date:"2026-11-12",quoted_at:new Date(at).toISOString(),recv_ts:at,source:"feed_snapshot",ask_prices:[base+step*(seq+1)],ask_volumes:[7],bid_prices:[base+step*seq],bid_volumes:[6],total_ask_volume:7,total_bid_volume:6}]}});
 });
 await page.goto(`${gateway}/trading/markets${market==="us"?"/overseas-stock":""}`,{waitUntil:"domcontentloaded"});
 await expect(page.locator('[data-desk-orderbook-source="stream"]')).toHaveText("실시간");
 const started=Date.now(),before=requests;
 const connectionsBefore=await page.evaluate(()=>(window as unknown as {r2Book:{connections:number}}).r2Book.connections);
 await page.evaluate(()=>{
  const c=(window as unknown as {r2Book:{changes:number;last:string;samples:unknown[];sequence:number;frames:number}}).r2Book;c.last="실시간";
  const read=()=>{const label=document.querySelector('[data-desk-orderbook-source]')?.textContent??"";if(label&&label!==c.last){c.changes++;c.last=label}c.samples.push({at:Date.now(),label,sequence:c.sequence,frames:c.frames,head:document.querySelector('[data-desk-orderbook-source]')?.parentElement?.parentElement?.textContent})};
  new MutationObserver(()=>{const label=document.querySelector('[data-desk-orderbook-source]')?.textContent??"";if(label&&label!==c.last){c.changes++;c.last=label}}).observe(document.body,{subtree:true,childList:true,characterData:true});
  read();window.setInterval(read,1000);
 });
 await page.waitForTimeout(60_000);
 const result=await page.evaluate(()=>(window as unknown as {r2Book:unknown}).r2Book) as {changes:number;connections:number;frames:number;samples:unknown[]};
 writeFileSync(info.outputPath(`${market}-rare-60s.json`),JSON.stringify({started,ended:Date.now(),connectionsBefore,requestsBefore:before,requestsAfter:requests,...result},null,2));
 expect(result.changes).toBe(0);expect(result.connections-connectionsBefore).toBe(0);expect(result.frames).toBeGreaterThanOrEqual(3);expect(requests-before).toBeGreaterThan(0);
 await expect(page.locator('[data-desk-orderbook-source="stream"]')).toHaveText("실시간");
 await page.screenshot({path:info.outputPath(`${market}-rare-60s.png`)});
});
