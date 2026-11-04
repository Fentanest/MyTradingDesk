/** WTS-FLICKER: real Chromium, deterministic one-second quote input, no live writes. */
import { test, expect } from '../support/n13-offline';
import { brokerCapabilities } from '../support/broker-capabilities.generated';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';

const phase = process.env.WTS_FLICKER_PHASE ?? 'after';
const out = process.env.N13_ARTIFACT_DIR!;
test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH }, video: 'off', trace: 'off' });
for (const market of ['kr', 'us'] as const) test(`Flicker ${market}: 30 seconds at 1440 light`, async ({page}) => {
  test.setTimeout(120000);
  const dir = path.join(out, phase, market); mkdirSync(dir, {recursive: true});
  const code = market === 'kr' ? '005930' : 'AAPL';
  const fixed = market === 'kr' ? '2026-11-05T01:00:00Z' : '2026-11-04T15:00:00Z';
  await page.clock.setFixedTime(new Date(fixed));
  await page.addInitScript(({market, code, fixed}) => {
    localStorage.setItem('theme', 'light');
    const Original = window.EventSource;
    class Quotes extends EventTarget {
      static CONNECTING=0; static OPEN=1; static CLOSED=2;
      readyState=1; onopen: ((e: Event)=>void)|null=null; onmessage: ((e: MessageEvent)=>void)|null=null;
      onerror=null; timer=0; withCredentials=false; url: string;
      constructor(url: string|URL) {
        super(); this.url=String(url);
        if (!this.url.includes('/realtime/stream?')) return new Original(url) as unknown as Quotes;
        let n=0;
        this.timer=window.setInterval(()=>{
          n++; const t = new Date(Date.parse(fixed)+n*1000);
          const local = new Date(t.getTime()+(market==='kr'?9:-5)*3600000).toISOString();
          const kst = new Date(t.getTime()+9*3600000).toISOString();
          const data=JSON.stringify({code, price: (market==='kr'?80000:250)+n*(market==='kr'?100:0.1), change:1000, change_pct:1.25,
            feed_mode:'unified', session_code:'regular', session:'regular', present:true, recv_ts:t.getTime(),
            date:local.slice(0,10).replaceAll('-',''), trade_time:local.slice(11,19).replaceAll(':',''),
            tz:market==='kr'?'Asia/Seoul':'America/New_York', kor_date:kst.slice(0,10).replaceAll('-',''),kor_time:kst.slice(11,19).replaceAll(':',''),
            trade_volume:1,acc_volume:1000+n,open:market==='kr'?79000:248,high:market==='kr'?90000:260,low:market==='kr'?78000:247});
          this.onmessage?.(new MessageEvent('message',{data}));
          this.dispatchEvent(new MessageEvent('tick',{data}));
        },1000);
        setTimeout(()=>this.onopen?.(new Event('open')),0);
      }
      close(){clearInterval(this.timer);this.readyState=2;}
    }
    Object.defineProperty(window,'EventSource',{value:Quotes,configurable:true});
  }, {market, code, fixed});
  let buyableCalls=0, blocked=0;
  await page.route('**/*', r => !['GET','HEAD'].includes(r.request().method()) ? (blocked++,r.abort('blockedbyclient')) : r.fallback());
  await page.route('**/api/auth/status',r=>r.fulfill({json:{authenticated:true,mode:'prod'}}));
  await page.route('**/api/*/order/capability?*',r=>r.fulfill({json:{broker:'kis',profile:'prod',stock_code:code,action:'BUY',
    broker_capabilities:brokerCapabilities('kis'),routing_mode:market==='kr'?'sor_supported':'account_level',allowed_venues:['SOR'],default_venue:'SOR',
    capability_revision:'flicker',basis:'confirmed',calendar_state:'KnownOpen'}}));
  await page.route(/\/api\/(domestic-stock\/account\/buyable\/|overseas-stock\/account\/inquire-psamount)/,async r=>{
    buyableCalls++;await new Promise(resolve=>setTimeout(resolve,350));
    await r.fulfill({json:market==='kr'?{status:'success',data:{amount:1000000,quantity:10}}:{rt_cd:'0',output:{ovrs_ord_psbl_amt:'10000',max_ord_psbl_qty:'10'}}});
  });
  await page.route('**/api/overseas-stock/capabilities?*',r=>r.fulfill({json:{overseas:true,reservation:true,policy:{enabled:true}}}));
  await page.route('**/api/markets/overseas/session-authority?*',r=>r.fulfill({json:{schema_version:1,market:'us',exchange:'NAS',state:'open',reason:'fixture',
    as_of:Date.parse(fixed)/1000,valid_until:Date.parse(fixed)/1000+30,active_session:'regular',trading_date:'2026-11-04',session_start_ts:Date.parse('2026-11-04T14:30:00Z')/1000,
    calendar_state:'confirmed_open',basis:'confirmed',slot_generation:'a'.repeat(64),calendar_generation:'b'.repeat(64),authority_generation:'c'.repeat(64)}}));
  await page.route(/\/api\/markets\/realtime\/(minute|daily)-candles\//,r=>{
    const period=new URL(r.request().url()).searchParams.get('period')??'D';
    return r.fulfill({json:{stock_code:code,source:'fixture',venue:'unified',period,candles:Array.from({length:40},(_,i)=>({ts:Date.parse(fixed)/1000-(40-i)*86400,o:79000+i*10,h:81000+i*10,l:78000+i*10,c:80000+i*10,v:100+i,finality:'final'})),current_bar_state:'present',expected_source_axis:'U'}});
  });
  await page.route('**/api/markets/overseas/candles/*',r=>r.fulfill({json:{source:'fixture',symbol:code,exchange:'NAS',period:'D',timezone:'America/New_York',session:'all',session_exact:true,
    candles:Array.from({length:40},(_,i)=>({ts:Date.parse('2026-11-04')/1000-(39-i)*86400,o:248+i/10,h:252+i/10,l:247+i/10,c:250+i/10,v:100+i,finality:'final',trading_date:'2026-11-04'})),current_bar_state:'present',expected_source_axis:'official_regular'}}));
  await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets${market==='us'?'/overseas-stock':''}`,{waitUntil:'domcontentloaded'});
  await expect(page.locator('button[data-desk-symbol]').first()).toBeVisible();
  if(await page.locator('html').getAttribute('data-theme')!=='light') await page.getByRole('button',{name:/라이트|다크|테마/}).first().click();
  await expect.poll(()=>buyableCalls).toBeGreaterThan(1);
  await page.waitForTimeout(500);
  await page.evaluate(()=>{
    const state={start:performance.now(),samples:[] as unknown[]};
    (window as unknown as {flicker:unknown}).flicker=state;
    setInterval(()=>{
      const label=[...document.querySelectorAll('.ds-stat-label')].find(e=>e.textContent==='주문 가능')?.parentElement;
      const reason=document.querySelector('[data-testid="desk-submit-reason"]');
      const symbol=document.querySelector('button[data-desk-symbol]');
      const submit=[...document.querySelectorAll('button')].find(e=>e.textContent==='주문 전송');
      const ratio=[...document.querySelectorAll('button')].find(e=>e.textContent==='25%');
      const source=[...symbol?.querySelectorAll('span')??[]].find(e=>e.textContent?.startsWith('마지막 체결'));
      state.samples.push({ms:performance.now()-state.start,quantity:label?.textContent,reason:reason?.textContent??'',
        rowHeight:symbol?.getBoundingClientRect().height,submitY:submit?.getBoundingClientRect().y,ratioOpacity:ratio?getComputedStyle(ratio).opacity:null,
        sourceFont:source?getComputedStyle(source).fontSize:null,valueFont:symbol?.querySelector('[data-desk-list-value]')?getComputedStyle(symbol.querySelector('[data-desk-list-value]')!).fontSize:null});
    },50);
  });
  const started=Date.now();let frame=0;
  while(Date.now()-started<30500){await page.screenshot({path:path.join(dir,`frame-${String(frame++).padStart(3,'0')}.png`)});await page.waitForTimeout(400);}
  const result=await page.evaluate(()=>(window as unknown as {flicker:{samples:Array<{quantity:string,reason:string,submitY:number,rowHeight:number,sourceFont:string,valueFont:string,ratioOpacity:string}>}}).flicker);
  const samples=result.samples;
  const flashes=samples.filter((s,i)=>i>0&&/계산 중|매수 가능 수량 확인 중/.test(s.quantity+s.reason)&&!/계산 중|매수 가능 수량 확인 중/.test(samples[i-1].quantity+samples[i-1].reason)).length;
  const report={market,phase,frames:frame,durationMs:Date.now()-started,buyableCalls,blocked,flashes,
    rowHeights:[...new Set(samples.map(s=>s.rowHeight))],submitY:[...new Set(samples.map(s=>s.submitY))],ratioOpacity:[...new Set(samples.map(s=>s.ratioOpacity))],fonts:samples.at(-1),samples};
  writeFileSync(path.join(dir,'metrics.json'),JSON.stringify(report,null,2));
  await page.locator('button[data-desk-symbol]').first().screenshot({path:path.join(dir,'watchlist.png')});
  if(phase==='after'){expect(flashes).toBe(0);expect(report.rowHeights).toHaveLength(1);expect(report.submitY).toHaveLength(1);expect(report.ratioOpacity).toEqual(['1']);expect(samples.at(-1)?.sourceFont).toBe(samples.at(-1)?.valueFont);}
});
