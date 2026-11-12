/** UI + actual Go price handler. The provider fixture reproduces persisted
 * raw D/3m/journal rows; expected prices are never returned as canned DTOs. */
import {test,expect} from '../support/n13-offline';
import {mkdirSync,writeFileSync} from 'node:fs';
import path from 'node:path';
const gateway=process.env.WEB_GATEWAY_URL!;
const proxy=process.env.WTS_PREOPEN_PROXY!;
const out=path.resolve(__dirname,'../../../.sol-logs/WTS-LAST-VALUE-PREOPEN/e2e');
test.use({video:'off',trace:'off',launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH}});
const cases=[
 {name:'krx-preopen',market:'kr',session:'J',axis:'krx',price:1291000,rate:'6.52',at:'2026-11-11T22:19:00Z',active:null},
 {name:'nxt-preopen',market:'kr',session:'NX',axis:'nxt',price:1290000,rate:'6.44',at:'2026-11-11T22:19:00Z',active:null},
 {name:'unified-preopen',market:'kr',session:'UN',axis:'unified',price:1290000,rate:'6.44',at:'2026-11-11T22:19:00Z',active:null},
 {name:'us-preopen-no-trade',market:'us',session:'regular',axis:'regular',price:355.53,rate:'2.02',at:'2026-11-12T08:59:00Z',active:null},
 {name:'us-after-vs-regular',market:'us',session:'after',axis:'after',price:355.83,rate:'2.10',at:'2026-11-11T23:01:45Z',active:'after'},
];
test('preopen raw zero-volume rows never replace the latest real value or its prior regular basis',async({context})=>{
 test.setTimeout(240_000);mkdirSync(out,{recursive:true});
 const fixture=new URL(proxy);expect(fixture.hostname).toBe('127.0.0.1');expect(fixture.protocol).toBe('http:');expect(fixture.username).toBe('');
 for(const c of cases){
  const page=await context.newPage();await page.clock.setFixedTime(new Date(c.at));const kr=c.market==='kr',code=kr?'000660':'AAPL';let sends=0;const replies:unknown[]=[];
  page.on('request',r=>{if(r.method()!=='GET'&&/\/orders?\/(?:cash|submit|execute)/.test(r.url()))sends++});
  await page.route('**/api/markets/watchlists/'+(kr?'domestic':'overseas'),r=>r.fulfill({json:{status:'success',data:{entries:[kr?{code,name:'SK하이닉스',exchange:'kospi'}:{symbol:code,name:'Apple',exchange:'NAS'}]}}}));
  await page.route('**/api/markets/overseas/session-authority?*',r=>{const now=Date.parse(c.at)/1000;return r.fulfill({json:{schema_version:1,market:'us',exchange:new URL(r.request().url()).searchParams.get('exchange')??'NAS',state:c.active?'open':'closed',reason:'fixture',as_of:now,valid_until:now+30,active_session:c.active,trading_date:'2026-11-11',session_start_ts:c.active?now-7200:null,calendar_state:c.active?'confirmed_open':'confirmed_closed',basis:'confirmed',slot_generation:'a'.repeat(64),calendar_generation:'b'.repeat(64),authority_generation:'c'.repeat(64)}})});
  await page.route('**/api/markets/realtime/prices?*',async r=>{
   const u=new URL(r.request().url());if(u.searchParams.get('include_stale')!=='true')return r.fulfill({json:{quotes:[{code,present:false}]}});
   u.searchParams.set('fixture_asof',c.at);const response=await r.fetch({url:fixture.origin+'/api/markets/realtime/prices?'+u.searchParams});const body=await response.json();replies.push(body);writeFileSync(path.join(out,c.name+'.requests.json'),JSON.stringify({request:u.searchParams.toString(),replies},null,2));return r.fulfill({response});
  });
  const stamp=kr?'2026-11-11T10:57:00Z':'2026-11-11T21:57:00Z';
  await page.route('**/api/markets/trends/today?*',r=>r.fulfill({json:{status:'success',data:{market:kr?'domestic':'overseas',date:'2026-11-11',session:kr?({J:'regular',NX:'nxt',UN:'integrated'} as any)[c.session]:c.session,series:[{symbol:kr?'A'+code:code,date:'2026-11-11',points:[0,1,2].map(i=>({timestamp:Date.parse(stamp)-(2-i)*30000,price:c.price-2+i}))}]}}}));
  await page.goto(gateway+(kr?'/trading/markets':'/trading/markets/overseas-stock'));
  if(kr)await page.getByRole('button',{name:({J:'정규장',NX:'NXT',UN:'통합'} as any)[c.session],exact:true}).click();
  const row=page.locator(`[data-desk-symbol="${code}"]`);await expect(row).toContainText(kr?c.price.toLocaleString('en-US'):c.price.toFixed(2));await expect(row).toContainText(c.rate+'%');await row.click();
  await expect(page.locator('[data-desk-current-price]')).toContainText(kr?c.price.toLocaleString('en-US'):c.price.toFixed(2));
  const basis=page.locator('[data-desk-price-source]').first();await expect(basis).toContainText('2026. 11. 11.');await expect(basis).not.toContainText('2026. 11. 12.');
  if(c.axis==='krx'||c.axis==='nxt'||c.axis==='after')await expect(basis).toContainText('장후 체결');
  if(c.axis==='krx')await expect(basis).toContainText('19:57:00');if(c.axis==='unified')await expect(basis).toContainText('19:59:59');
  const expected=replies.flatMap((r:any)=>r.quotes??[]).filter((q:any)=>q.quote_axis===c.axis&&q.price===c.price);expect(expected.length).toBeGreaterThan(0);
  const quote:any=expected.at(-1);expect(quote.price_date).toBe('2026-11-11');expect(quote.previous_close).toBe(kr?1212000:348.5);expect(quote.previous_close_date).toBe('2026-11-10');expect(quote.change_pct).not.toBe(0);
  await expect(page.getByPlaceholder('호가를 클릭하거나 입력')).toHaveValue('');await expect(page.getByRole('button',{name:'주문 전송',exact:true})).toBeDisabled();
  await page.evaluate(()=>{const labels:string[]=[],missing:string[]=[];const check=()=>{const label=document.querySelector('[data-desk-price-source]')?.textContent??'';if(labels.at(-1)!==label)labels.push(label);if(/시세 조회 실패|등락률 없음/.test(document.body.innerText))missing.push(document.body.innerText)};const observer=new MutationObserver(check);observer.observe(document.body,{subtree:true,childList:true,characterData:true});Object.assign(window,{__preopenLabels:labels,__preopenMissing:missing,__preopenObserver:observer});check()});
  await page.waitForTimeout(6500);const observations=await page.evaluate(()=>({labels:(window as any).__preopenLabels,missing:(window as any).__preopenMissing.length}));expect(observations.labels).toHaveLength(1);expect(observations.missing).toBe(0);expect(sends).toBe(0);
  await page.screenshot({path:path.join(out,c.name+'.png'),fullPage:true});writeFileSync(path.join(out,c.name+'.json'),JSON.stringify({case:c,replies,observations,sends},null,2));await page.close();
 }
});
