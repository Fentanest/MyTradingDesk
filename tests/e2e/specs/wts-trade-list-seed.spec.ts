/** WTS-TRADE-LIST-SEED: 화면 진입 때 체결 목록이 최근 체결로 채워지고, 실시간과 이어지며, 실패는 고정 문구다. 주문 전송 없음. */
import { test, expect } from '../support/n13-offline';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const out=path.resolve(__dirname,'../../.sonnet-logs/WTS-TRADE-LIST-SEED');
const gateway=process.env.WEB_GATEWAY_URL!;
test.use({video:'off',trace:'off',launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH}});
const at='2026-11-10T01:10:00Z'; // 화 10:10 KST
const date='2026-11-10';
const entries=[{code:'005930',name:'삼성전자',price:208000},{code:'000660',name:'SK하이닉스',price:1290000}];
async function setup(page:any,opts:{open:boolean;skipped?:Record<string,string>;bookFail?:boolean}){
 await page.clock.setFixedTime(new Date(at));
 await page.route('**/api/auth/status',(r:any)=>r.fulfill({json:{authenticated:true,mode:'prod',can_switch_mode:false,cooldown_remaining:0}}));
 await page.route('**/api/execution/live-orders',(r:any)=>r.fulfill({json:{enabled:true,message:'fixture'}}));
 await page.route('**/api/execution/providers',(r:any)=>r.fulfill({json:{providers:[{provider:'kis',label:'한국투자증권',profiles:['prod'],fill_kind:'native'}],default_provider:'kis',default_profile:'prod'}}));
 await page.route('**/api/markets/watchlists/domestic',(r:any)=>r.fulfill({json:{status:'success',data:{entries:entries.map(e=>({code:e.code,name:e.name,exchange:'kospi'}))}}}));
 await page.route('**/api/markets/realtime/prices?*',(r:any)=>{
  const codes=(new URL(r.request().url()).searchParams.get('codes')??'').split(',');
  return r.fulfill({json:{quotes:codes.map(code=>({code,present:true,price:entries.find(e=>e.code===code)?.price??1,change:0,change_pct:0,feed_mode:'krx'}))}});
 });
 await page.route('**/api/markets/trends/today?*',(r:any)=>r.fulfill({json:{status:'success',data:{market:'domestic',date,session:'integrated',session_open:opts.open,skipped:opts.skipped,
  series:[{symbol:'A005930',date,session:'integrated',points:[0,1,2].map(i=>({timestamp:Date.parse('2026-11-10T00:31:00Z')+i*30000,price:208000+i}))}]}}}));
 if(opts.bookFail)await page.route('**/api/markets/realtime/orderbook?*',(r:any)=>r.fulfill({status:502,json:{market:'kr',quote_axis:'unified',query_failed:true,orderbooks:[{stock_code:'005930',quote_axis:'unified',present:true,price_date:date,quoted_at:'2026-11-10T00:59:00Z',source:'feed_snapshot',ask_prices:[208500],ask_volumes:[3],bid_prices:[208000],bid_volumes:[4],total_bid_volume:4,total_ask_volume:3,recv_ts:1}]}}));
}

const seedRows=[{time:'10:09:58',price:208100,qty:5},{time:'10:09:40',price:208000,qty:2},{time:'10:09:10',price:207900,qty:7}];
async function tapeText(page:any){return ((await page.locator('[data-desk-tape]').first().innerText())||'').replace(/\s+/g,' ').trim();}
async function openDesk(page:any,afterClick?:()=>void){
 await page.goto(gateway+'/trading/markets');
 await page.locator('[data-desk-symbol="005930"]').click();
 afterClick?.();
 await expect(page.locator('[data-desk-tape]').first()).toBeVisible({timeout:30_000});
}
test('진입 때 최근 체결이 시각 그대로 채워지고, 늦게 도착한 초기 목록이 먼저 받은 실시간 체결을 덮지 않는다',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 fixture');test.setTimeout(120_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 const queries:string[]=[];
 await page.route('**/api/markets/realtime/recent-trades?*',async(r:any)=>{queries.push(new URL(r.request().url()).search);if(!r.request().url().includes('code=005930'))return r.fulfill({json:{market:'kr',axis:'unified',code:'000660',status:'ok',trades:[]}});await new Promise(res=>setTimeout(res,4000));return r.fulfill({json:{market:'kr',axis:'unified',code:'005930',status:'ok',source:'ls-t8454',trades:seedRows}});});
 let armed=false;
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>{
  const send=armed;armed=false;
  const body=send?`retry: 300\ndata: ${JSON.stringify({code:'005930',price:208200,feed_mode:'unified',present:true,recv_ts:Date.parse(at),trade_volume:3,acc_volume:1000,date:'20261110',trade_time:'101001',tz:'Asia/Seoul'})}\n\n`:'retry: 300\n: keepalive\n\n';
  return r.fulfill({contentType:'text/event-stream',body});});
 await openDesk(page,()=>{armed=true;});
 const seen:{t:number;text:string}[]=[];const t0=Date.now();
 for(let i=0;i<9;i++){seen.push({t:Math.round((Date.now()-t0)/100)/10,text:await tapeText(page)});await page.waitForTimeout(1000);}
 writeFileSync(path.join(out,'e2e-tape-late-seed.json'),JSON.stringify({queries,seen},null,2));
 await page.screenshot({path:path.join(out,'e2e-tape-late-seed.png'),fullPage:true});
 // 실시간 체결(10:10:01)이 먼저 보이고, 초기 목록이 도착한 뒤에도 사라지지 않으며 그 아래에 최근 체결이 시각 순으로 붙는다.
 const first=(seen.find(x=>x.text.includes('10:10:01'))??seen[0]).text,last=seen[seen.length-1].text;
 expect(first).toContain('10:10:01');expect(first).not.toContain('10:09:58');
 const order=['10:10:01','10:09:58','10:09:40','10:09:10'].map(t=>last.indexOf(t));
 expect(order.every(i=>i>=0)).toBe(true);expect([...order].sort((a,b)=>a-b)).toEqual(order);
 expect(last).not.toContain('조회 실패');
 expect(queries.filter(q=>q.includes('code=005930')).length).toBe(1);expect(queries.find(q=>q.includes('code=005930'))!).toContain('venue=unified');
 // 안정 구간(초기 목록 도착 뒤)에는 목록 문구가 변하지 않는다.
 const tail=seen.slice(-4).map(s=>s.text);expect(new Set(tail).size).toBe(1);
});
test('초기 체결 조회 실패는 빈 목록 대신 고정 문구로 밝히고 배경 갱신으로 깜빡이지 않으며 다시 묻지 않는다',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 fixture');test.setTimeout(120_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 let asked=0;const codes:string[]=[];
 await page.route('**/api/markets/realtime/recent-trades?*',(r:any)=>{asked++;codes.push(new URL(r.request().url()).searchParams.get('code')!);return r.fulfill({status:502,json:{error:'조회 실패'}});});
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>r.fulfill({contentType:'text/event-stream',body:'retry: 300\n: keepalive\n\n'}));
 await openDesk(page);
 await expect(page.locator('[data-desk-tape]').first()).toContainText('초기 체결 목록 조회 실패',{timeout:15_000});
 const before=asked;
 const seen:string[]=[];for(let i=0;i<10;i++){seen.push(await tapeText(page));await page.waitForTimeout(3000);}
 writeFileSync(path.join(out,'e2e-tape-seed-failed.json'),JSON.stringify({asked,codes,seen},null,2));
 await page.screenshot({path:path.join(out,'e2e-tape-seed-failed.png'),fullPage:true});
 expect(new Set(seen).size).toBe(1);expect(asked).toBe(before); // 실패 뒤 30초 동안 다시 묻지 않는다(종목 선택 때 1회씩만 — 기본 선택 000660 1회 + 005930 1회)
});
test('기록 없는 응답은 고정 문구로 밝힌다',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 fixture');test.setTimeout(90_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 await page.route('**/api/markets/realtime/recent-trades?*',(r:any)=>r.fulfill({json:{market:'kr',axis:'unified',code:'005930',status:'empty',trades:[]}}));
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>r.fulfill({contentType:'text/event-stream',body:'retry: 300\n: keepalive\n\n'}));
 await openDesk(page);
 await expect(page.locator('[data-desk-tape]').first()).toContainText('조회된 최근 체결이 없습니다',{timeout:15_000});
 await page.screenshot({path:path.join(out,'e2e-tape-seed-empty.png'),fullPage:true});
});
test('[검수 반례] 조회 완료 A → 조회 중 B → A 복귀: A 의 초기 목록이 다시 보이고 진입마다 조회는 1회씩이다',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 fixture');test.setTimeout(120_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 const asked:string[]=[];
 await page.route('**/api/markets/realtime/recent-trades?*',async(r:any)=>{
  const code=new URL(r.request().url()).searchParams.get('code')!;asked.push(code);
  if(code==='000660'){await new Promise(res=>setTimeout(res,6000));return r.fulfill({json:{market:'kr',axis:'unified',code,status:'ok',trades:[{time:'10:09:50',price:1290000,qty:1}]}});}
  return r.fulfill({json:{market:'kr',axis:'unified',code,status:'ok',trades:seedRows}});
 });
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>r.fulfill({contentType:'text/event-stream',body:'retry: 300\n: keepalive\n\n'}));
 await openDesk(page);
 await expect(page.locator('[data-desk-tape]').first()).toContainText('10:09:58',{timeout:15_000}); // A 완료
 await page.locator('[data-desk-symbol="000660"]').click(); // B 조회 중(6초 지연)
 await page.waitForTimeout(1000);
 await page.locator('[data-desk-symbol="005930"]').click(); // B 가 끝나기 전에 A 복귀
 const seen:string[]=[];
 for(let i=0;i<8;i++){seen.push(await tapeText(page));await page.waitForTimeout(1000);}
 writeFileSync(path.join(out,'e2e-tape-reentry.json'),JSON.stringify({asked,seen},null,2));
 await page.screenshot({path:path.join(out,'e2e-tape-reentry.png'),fullPage:true});
 expect(seen[seen.length-1]).toContain('10:09:58');expect(seen[seen.length-1]).toContain('10:09:10');
 expect(seen[seen.length-1]).not.toContain('10:09:50'); // B 의 늦은 응답이 A 화면에 섞이지 않는다
 expect(asked.filter(c=>c==='005930').length).toBe(2); // 진입마다 1회(재진입 1회 포함), 재렌더·반복 조회 없음
 expect(asked.filter(c=>c==='000660').length).toBe(2); // 기본 선택 + 클릭 진입
});
test('[검수 반례 C2] 연속 여부를 알 수 없는 응답은 「체결 없음」이 아니라 불명 사유의 고정 문구로 밝히고 깜빡이지 않는다',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 fixture');test.setTimeout(90_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 await page.route('**/api/markets/realtime/recent-trades?*',(r:any)=>r.fulfill({json:{market:'kr',axis:'unified',code:'005930',status:'incomplete',reason:'continuation_unknown',source:'ls-t8454',trades:[]}}));
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>r.fulfill({contentType:'text/event-stream',body:'retry: 300\n: keepalive\n\n'}));
 await openDesk(page);
 const tape=page.locator('[data-desk-tape]').first();
 await expect(tape).toContainText('연속 여부를 확인할 수 없어',{timeout:15_000});
 const seen:string[]=[];for(let i=0;i<6;i++){seen.push(await tapeText(page));await page.waitForTimeout(2000);}
 writeFileSync(path.join(out,'e2e-tape-seed-unknown-cont.json'),JSON.stringify({seen},null,2));
 await page.screenshot({path:path.join(out,'e2e-tape-seed-incomplete.png'),fullPage:true});
 expect(new Set(seen).size).toBe(1);
 for(const text of seen){expect(text).toContain('이전 체결이 더 있을 수 있습니다');expect(text).not.toContain('조회된 최근 체결이 없습니다');expect(text).not.toContain('아직 체결이 없습니다');}
});
const noteStyle=(page:any)=>page.locator('[data-desk-tape] [data-desk-tape-note]').first().evaluate((el:HTMLElement)=>{const c=getComputedStyle(el);return{kind:el.dataset.deskTapeNote,role:el.getAttribute('role'),className:el.className,color:c.color,fontSize:c.fontSize,fontWeight:c.fontWeight,background:c.backgroundColor,border:c.borderTopStyle+' '+c.borderTopColor,text:el.textContent};});
test('[검수 반례 C3] 조회 실패와 정상 안내는 문구가 아니어도 역할·양식·색으로 구별된다',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 fixture');test.setTimeout(90_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 await page.route('**/api/markets/realtime/recent-trades?*',(r:any)=>new URL(r.request().url()).searchParams.get('code')==='000660'
  ?r.fulfill({status:502,json:{error:'조회 실패'}})
  :r.fulfill({json:{market:'kr',axis:'unified',code:'005930',status:'incomplete',reason:'more_available',source:'ls-t8454',trades:seedRows}}));
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>r.fulfill({contentType:'text/event-stream',body:'retry: 300\n: keepalive\n\n'}));
 await page.goto(gateway+'/trading/markets'); // 기본 선택 000660 → 조회 실패
 const tape=page.locator('[data-desk-tape]').first();
 await expect(tape).toContainText('초기 체결 목록 조회 실패',{timeout:30_000});
 const failed=await noteStyle(page);
 await page.locator('[data-desk-symbol="005930"]').click();
 await expect(tape).toContainText('이전 체결이 더 있다고 알렸습니다',{timeout:15_000});
 const notice=await noteStyle(page);
 writeFileSync(path.join(out,'e2e-tape-note-styles.json'),JSON.stringify({failed,notice},null,2));
 await page.screenshot({path:path.join(out,'e2e-tape-note-notice.png'),fullPage:true});
 expect(failed.kind).toBe('failed');expect(notice.kind).toBe('notice');
 expect(failed.role).toBe('alert');expect(notice.role).toBe('status');
 expect(failed.className).not.toBe(notice.className);expect(failed.color).not.toBe(notice.color);
});
test('[검수 관찰] 같은 종목·축 재진입은 새 조회를 기다리는 동안에도 그 문맥의 안내가 사라지지 않는다',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 fixture');test.setTimeout(120_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 let aCalls=0;
 await page.route('**/api/markets/realtime/recent-trades?*',async(r:any)=>{
  const code=new URL(r.request().url()).searchParams.get('code')!;
  if(code==='000660'){await new Promise(res=>setTimeout(res,6000));return r.fulfill({json:{market:'kr',axis:'unified',code,status:'ok',trades:[{time:'10:09:50',price:1290000,qty:1}]}});}
  if(++aCalls>1)await new Promise(res=>setTimeout(res,1500)); // 재진입 조회는 1.5초 지연
  return r.fulfill({json:{market:'kr',axis:'unified',code,status:'incomplete',reason:'more_available',source:'ls-t8454',trades:seedRows}});
 });
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>r.fulfill({contentType:'text/event-stream',body:'retry: 300\n: keepalive\n\n'}));
 await openDesk(page);
 const tape=page.locator('[data-desk-tape]').first();
 await expect(tape).toContainText('이전 체결이 더 있다고 알렸습니다',{timeout:15_000}); // A 완료
 await page.locator('[data-desk-symbol="000660"]').click(); // B 조회 중
 await page.waitForTimeout(1000);
 await page.evaluate(()=>{const w=window as any;w.__notes=[];const rec=()=>{const el=document.querySelector('[data-desk-tape] [data-desk-tape-note]');w.__notes.push({t:Math.round(performance.now()),text:el?el.textContent:null});};rec();new MutationObserver(rec).observe(document.body,{subtree:true,childList:true,characterData:true,attributes:true});});
 await page.locator('[data-desk-symbol="005930"]').click(); // A 재진입(새 조회 1.5초 대기)
 await page.waitForTimeout(4000);
 const notes:{t:number;text:string|null}[]=await page.evaluate(()=>(window as any).__notes);
 writeFileSync(path.join(out,'e2e-tape-reentry-note.json'),JSON.stringify({aCalls,notes},null,2));
 const first=notes.findIndex(n=>n.text?.includes('이전 체결이 더 있다고 알렸습니다'));
 expect(first).toBeGreaterThanOrEqual(0);
 expect(notes.slice(first).filter(n=>!n.text?.includes('이전 체결이 더 있다고 알렸습니다'))).toEqual([]); // 한 번 나타난 뒤 사라지지 않는다
 expect(aCalls).toBe(2);
 await expect(tape).toContainText('10:09:58');
});
test('[검수 반례 C4] 같은 종목·축 재진입은 첫 프레임부터 그 문맥의 안내를 보인다(rAF·MutationObserver 표본에 빈 프레임 0)',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 fixture');test.setTimeout(120_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 let bCalls=0;
 await page.route('**/api/markets/realtime/recent-trades?*',async(r:any)=>{
  const code=new URL(r.request().url()).searchParams.get('code')!;
  if(code==='000660'){if(++bCalls>1)await new Promise(res=>setTimeout(res,1800));return r.fulfill({status:502,json:{error:'조회 실패'}});} // 재진입 새 응답은 1.8초 뒤 같은 실패
  return r.fulfill({json:{market:'kr',axis:'unified',code,status:'ok',source:'ls-t8454',trades:seedRows}});
 });
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>r.fulfill({contentType:'text/event-stream',body:'retry: 300\n: keepalive\n\n'}));
 await page.goto(gateway+'/trading/markets'); // 기본 선택 B(000660) → 실패 안내 기억
 const tape=page.locator('[data-desk-tape]').first();
 await expect(tape).toContainText('초기 체결 목록 조회 실패',{timeout:30_000});
 await page.locator('[data-desk-symbol="005930"]').click(); // A(정상, 안내 없음)
 await expect(tape).toContainText('10:09:58',{timeout:15_000});
 await page.evaluate(()=>{const w=window as any;w.__frames=[];w.__mutations=[];
  const snap=()=>{const el=document.querySelector('[data-desk-tape] [data-desk-tape-note]') as HTMLElement|null;return{t:Math.round(performance.now()),code:document.querySelector('[data-desk-selected-code]')?.getAttribute('data-desk-selected-code')??null,kind:el?.dataset.deskTapeNote??null,text:el?.textContent??null};};
  const loop=()=>{w.__frames.push(snap());if(w.__frames.length<400)requestAnimationFrame(loop);};requestAnimationFrame(loop);
  new MutationObserver(()=>w.__mutations.push(snap())).observe(document.body,{subtree:true,childList:true,characterData:true,attributes:true});});
 await page.locator('[data-desk-symbol="000660"]').click(); // B 재진입
 await page.waitForTimeout(4000);
 const {frames,mutations}=await page.evaluate(()=>({frames:(window as any).__frames,mutations:(window as any).__mutations}));
 const bad=(xs:any[])=>xs.filter(x=>x.code==='000660'&&!(x.kind==='failed'&&x.text?.includes('초기 체결 목록 조회 실패')));
 const bFrames=frames.filter((x:any)=>x.code==='000660'),bMut=mutations.filter((x:any)=>x.code==='000660');
 writeFileSync(path.join(out,'e2e-tape-reentry-frames.json'),JSON.stringify({bCalls,frames:frames.length,bFrames:bFrames.length,bMutations:bMut.length,badFrames:bad(frames),badMutations:bad(mutations),first:bFrames.slice(0,5),last:bFrames.slice(-2)},null,2));
 expect(bCalls).toBe(2);expect(bFrames.length).toBeGreaterThan(30);
 expect(bad(frames)).toEqual([]);expect(bad(mutations)).toEqual([]);
});
