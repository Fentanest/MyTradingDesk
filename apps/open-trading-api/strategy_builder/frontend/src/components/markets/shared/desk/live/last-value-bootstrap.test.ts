import "@/test-support/network-isolation";
import assert from 'node:assert/strict';
import test from 'node:test';
import {krDeskLiveAdapter} from './kr';
import {usDeskLiveAdapter} from './us';
import {getLastKnownPrices} from '@/lib/api/market';
import {applyDisplayQuoteBootstrap,createQuoteOnlyStore,quoteBootstrapDue} from './useQuoteOnlyStream';

test('a pending regular close is scoped to its symbol and clears on the completed quote',async t=>{
  const original=globalThis.fetch;
  t.after(()=>{globalThis.fetch=original});
  const code='000660';
  const key='kr:J:D:2026-11-27:000660,005930';
  const context={axis:'J' as const,state:'closed' as const,tradingDate:'2026-11-27'};
  const store=createQuoteOnlyStore();
  store.reset(key);
  const row=(symbol:string,price:number|null)=>({
    symbol, price, kind:'snapshot', market:'kr', quote_axis:'krx', source:price?'daily_close':'unavailable',
    price_date:price?'2026-11-27':'', quoted_at:price?'2026-11-27T06:30:00Z':null,
    observed_at:null, durable_at:null, stale_reason:price?'official_daily_close':'regular_close_pending',
    daily_close_reason:price?'':'regular_close_pending',
  });
  let price:number|null=null;
  globalThis.fetch=async()=>new Response(JSON.stringify({
    source:'ls-last-known',market:'kr',quote_axis:'krx',quotes:[row(code,price),row('005930',179100)],
  }));
  const refresh=async()=>applyDisplayQuoteBootstrap(store,await getLastKnownPrices([code,'005930'],'kr','krx'),'kr',context,key);
  await refresh();
  assert.deepEqual(store.getSnapshot().pendingCloseCodes,[code]);
  assert.equal(store.getSnapshot().error,null);
  assert.equal(store.getSnapshot().byCode['005930'].price,179100);
  assert.equal(quoteBootstrapDue({...store.getSnapshot(),lastFrameAt:1000},1000),true);
  price=1110000;
  await refresh();
  assert.deepEqual(store.getSnapshot().pendingCloseCodes,[]);
  assert.equal(store.getSnapshot().byCode[code].price,1110000);
});

test('both membership loaders finish without a live quote/identity request',async t=>{
 const original=globalThis.fetch;t.after(()=>{globalThis.fetch=original});const calls:string[]=[];
 globalThis.fetch=async input=>{const url=String(input);calls.push(url);if(url.includes('/watchlists/domestic'))return new Response(JSON.stringify({status:'success',data:{entries:[{code:'005930',name:'삼성전자',exchange:'kospi',symbol_verified:true}]}}));if(url.includes('/watchlists/overseas'))return new Response(JSON.stringify({status:'success',data:{entries:[{symbol:'AAPL',name:'Apple',exchange:'NAS'}]}}));throw new Error('unexpected non-membership request '+url)};
 for(const adapter of [krDeskLiveAdapter,usDeskLiveAdapter]){const patch=await adapter.fetchWatchlist!({code:'',session:'UN',timeframe:'D'});assert.equal(patch.overlay.watchlist?.length,1);assert.equal(patch.overlay.watchlist?.[0].quoteDisplayOnly,true)}
 assert.equal(calls.length,2);
});

test('stored-only display is explicit and later lookup failures keep the restored set and show one stable failure notice',async t=>{
 // 실제 재조회: 매 주기 「저장값 GET(stored_only) → 정식 GET」을 3번 돈다. 정식 GET 만 실패한다.
 const original=globalThis.fetch;t.after(()=>{globalThis.fetch=original});const reads:string[]=[];let failing=true;
 // 저장값은 주기마다 새로 기록된 값이다(값이 바뀌어도 정식 조회 실패 사실은 그대로여야 한다).
 const row=(n:number)=>{const at=new Date(Date.parse('2026-11-11T10:59:00Z')+n*1000).toISOString();return {kind:'snapshot',market:'kr',symbol:'005930',quote_axis:'unified',price:1290000+n*100,change:78000,change_pct:6.44,source:'feed_snapshot',price_date:'2026-11-11',quoted_at:at,observed_at:at,durable_at:at,stale_reason:'last_known_snapshot'}};
 globalThis.fetch=async input=>{const u=new URL(String(input),'http://fixture');const stored=u.searchParams.get('stored_only')==='true';reads.push(stored?'stored':'canonical');assert.equal(u.searchParams.get('include_stale'),'true');return Response.json({source:'last-known',market:'kr',quote_axis:'unified',quotes:[row(reads.length)],query_failed:!stored&&failing})};
 const {quoteLabelWithLookupError}=await import('./quote-display-time');
 const store=createQuoteOnlyStore(),key='kr:UN:open::005930';store.reset(key);const ctx={axis:'UN' as const,state:null,tradingDate:null};
 const seen:(string|null)[]=[];
 const cycle=async()=>{
  applyDisplayQuoteBootstrap(store,await getLastKnownPrices(['005930'],'kr','unified',{storedOnly:true}),'kr',ctx,key);seen.push(store.getSnapshot().error);
  applyDisplayQuoteBootstrap(store,await getLastKnownPrices(['005930'],'kr','unified'),'kr',ctx,key);seen.push(store.getSnapshot().error);
 };
 for(let i=0;i<3;i++)await cycle();
 assert.deepEqual(reads,['stored','canonical','stored','canonical','stored','canonical']);
 assert.equal(store.getSnapshot().byCode['005930'].price,1290000+6*100);
 // 첫 저장값 복원 때는 아직 정식 조회 결과가 없다. 그 뒤로는 저장값 성공이 정식 조회 실패를 지우지 않는다.
 const failed='시세 조회 실패 — 마지막 저장값을 표시 중';
 assert.deepEqual(seen,[null,failed,failed,failed,failed,failed]);
 // 화면 출처 문구에는 값의 출처와 실패 사실이 함께 실린다.
 assert.equal(quoteLabelWithLookupError('통합 · 마지막 체결 · 2026. 11. 11. 19:59:59 KST',store.getSnapshot().error),'통합 · 마지막 체결 · 2026. 11. 11. 19:59:59 KST · '+failed);
 // 정식 조회가 회복되면 한 번에 사라지고, 다음 저장값 조회도 다시 세우지 않는다.
 failing=false;await cycle();
 assert.deepEqual(seen.slice(6),[failed,null]);
 await cycle();assert.deepEqual(seen.slice(8),[null,null]);
 assert.equal(quoteLabelWithLookupError('라벨',store.getSnapshot().error),'라벨');
});

test('restored execution strength is displayed independently of book availability and never invented',async()=>{
 const {createElement}=await import('react');const {renderToStaticMarkup}=await import('react-dom/server');const {DeskOrderbookMetaStrip}=await import('../DeskPanels');const {KR_PRESENTATION,US_PRESENTATION}=await import('../presentation');
 const {toLastKnownQuoteSnapshot}=await import('./stream');
 for(const [market,p,code,axis] of [['kr',KR_PRESENTATION,'005930','unified'],['us',US_PRESENTATION,'AAPL','regular']] as const){
  const wire={kind:'snapshot' as const,market,symbol:code,quote_axis:axis,price:100,strength:114.7,source:'feed_snapshot',price_date:'2026-11-11',quoted_at:'2026-11-11T10:59:59Z',observed_at:'2026-11-11T10:59:59Z',durable_at:'2026-11-11T10:59:59Z',stale_reason:'last_known_snapshot'};
  const quote=toLastKnownQuoteSnapshot(wire,market)!;assert.equal(quote.strength,114.7);assert.equal(quote.ts,0);
  const html=renderToStaticMarkup(createElement(DeskOrderbookMetaStrip,{presentation:p,quote,status:{phase:'failed'}}));assert.match(html,/114[.]7%/);assert.match(html,/마지막/);
  const liveHtml=renderToStaticMarkup(createElement(DeskOrderbookMetaStrip,{presentation:p,quote,meta:{tradeStrength:120,tradeStrengthStatus:'live',orderbookStrength:null,expectedPrice:null,expectedVolume:null,spread:null,origin:'live',connected:true,syncedAt:'',displayOnly:false,orderEntryOnly:false}}));assert.match(liveHtml,/120[.]0%/);assert.doesNotMatch(liveHtml,/114[.]7%/);
  assert.equal(toLastKnownQuoteSnapshot({...wire,strength:undefined},market)!.strength,null);
 }
});

test('last book returns without waiting for demand registration, with valid data and query failure both retained next to the stored book',async t=>{
 const {fetchLastDeskOrderbook}=await import('./orderbook');
 const original=globalThis.fetch;t.after(()=>{globalThis.fetch=original});let registered=0;
 globalThis.fetch=async input=>{const u=new URL(String(input),'http://fixture');const axis=u.searchParams.get('venue')??u.searchParams.get('session');const market=u.searchParams.get('market');return Response.json({market,quote_axis:axis,query_failed:true,orderbooks:[{stock_code:'ONE',quote_axis:axis,present:true,price_date:'2026-11-11',quoted_at:'2026-11-11T06:45:41Z',source:'feed_snapshot',ask_prices:[101],ask_volumes:[9],bid_prices:[100],bid_volumes:[6],query_failed:true}]})};
 for(const [market,session] of [['kr','UN'],['us','regular']] as const){
  const patch=await fetchLastDeskOrderbook({code:'ONE',session,timeframe:'D'},market,()=>{registered++;return new Promise(()=>{})});
  assert.equal(patch.overlay.asks?.[0].px,101);assert.equal(patch.overlay.orderbookMeta?.displayOnly,true);assert.equal(patch.overlay.orderbookMeta?.queryFailed,true);assert.equal(patch.overlay.orderbookMeta?.error,"호가 조회 실패");assert.equal(patch.partialNote,"호가 조회 실패 · 마지막 호가");
 }
 assert.equal(registered,2);
});

test('R4-R7-OTHER-SYMBOL (new contract): no trade frame — another symbol\'s or its own — clears a failed canonical lookup; only a canonical success that includes it does',async()=>{
 const {quoteLookupErrorFor,quoteBootstrapDue}=await import('./useQuoteOnlyStream');const {quoteLabelWithLookupError}=await import('./quote-display-time');
 const failed='시세 조회 실패 — 마지막 저장값을 표시 중';
 const store=createQuoteOnlyStore(),key='kr:UN:open::005930,000660';store.reset(key);const at=Date.parse('2026-11-12T01:00:00Z');
 const quotes=['005930','000660'].map(symbol=>({kind:'snapshot' as const,market:'kr' as const,symbol,quote_axis:'unified' as const,price:100,source:'feed_snapshot',price_date:'2026-11-12',quoted_at:new Date(at).toISOString(),observed_at:new Date(at).toISOString(),durable_at:new Date(at).toISOString(),stale_reason:'last_known_snapshot'}));
 const ctx={axis:'UN' as const,state:'open' as const,tradingDate:null};
 applyDisplayQuoteBootstrap(store,{market:'kr',source:'last-known',quote_axis:'unified',quotes,query_failed:true},'kr',ctx,key);
 const frame=(code:string,s:number)=>({code,price:101,change:1,changeRate:1,axis:'UN' as const,tradeTs:at/1000+s,tradeTime:'10:00:0'+s,tradeVolume:3,accVolume:10,ts:at+s*1000,tradingDate:'2026-11-12',priceBasis:null,open:100,high:101,low:99,strength:null});
 const before=store.getSnapshot().byCode['005930'];
 // 검수 반례: 000660 체결 1건 — 005930 값·시각 불변, 실패 유지.
 assert.deepEqual(store.apply([frame('000660',1)],'UN','open',at+1000).map(x=>x.code),['000660']);
 assert.deepEqual(store.getSnapshot().byCode['005930'],before);
 assert.equal(quoteLabelWithLookupError('005930 마지막 체결',quoteLookupErrorFor(store.getSnapshot(),'005930')),'005930 마지막 체결 · '+failed);
 // 새 계약: 자기 실제 체결도 해제 근거가 아니다(000660·005930 모두 실패 유지). 실패가 남아 있으므로 재조회 대상.
 store.apply([frame('005930',2),frame('000660',3)],'UN','open',at+3000);
 assert.deepEqual(store.getSnapshot().errorCodes,['005930','000660']);
 assert.equal(quoteBootstrapDue(store.getSnapshot(),at+3000),true,'fresh frames must not skip the re-lookup while failures remain');
 // 두 종목을 포함한 정식 조회 성공만 해제한다.
 applyDisplayQuoteBootstrap(store,{market:'kr',source:'last-known',quote_axis:'unified',quotes,query_failed:false,requested_codes:['005930','000660']},'kr',ctx,key);
 assert.equal(store.getSnapshot().error,null);assert.deepEqual(store.getSnapshot().errorCodes,[]);
 assert.equal(quoteBootstrapDue(store.getSnapshot(),at+4000),false,'no failure left and frames fresh: the existing 30s staleness rule applies');
});

// ── 종목별 시세 조회 실패 상태 계약(R5) — 검수 반례 입력 그대로 ─────────────────────────────
const R5_AT=Date.parse('2026-11-12T01:00:00Z'),R5_CODES=['005930','000660','035420'],R5_KEY='kr:UN:open::'+R5_CODES.join(','),R5_CTX={axis:'UN' as const,state:'open' as const,tradingDate:null};
const r5Rows=(list=R5_CODES,date='2026-11-12',clock:string|null=new Date(R5_AT).toISOString())=>list.map(symbol=>({kind:'snapshot' as const,market:'kr' as const,symbol,quote_axis:'unified' as const,price:100,source:'feed_snapshot',price_date:date,quoted_at:clock,observed_at:new Date(R5_AT).toISOString(),durable_at:new Date(R5_AT).toISOString(),stale_reason:'last_known_snapshot'}));
const r5Boot=(s:ReturnType<typeof createQuoteOnlyStore>,quotes=r5Rows())=>applyDisplayQuoteBootstrap(s,{market:'kr',source:'last-known',quote_axis:'unified',quotes,query_failed:true},'kr',R5_CTX,R5_KEY);
const r5Frame=(code:string,n=1)=>({code,price:101,change:1,changeRate:1,axis:'UN' as const,tradeTs:R5_AT/1000+n,tradeTime:'10:00:01',tradeVolume:3,accVolume:10,ts:R5_AT+n*1000,tradingDate:'2026-11-12',priceBasis:null,open:100,high:101,low:99,strength:null});
const r5Failed=async(s:ReturnType<typeof createQuoteOnlyStore>)=>{const {quoteLookupErrorFor}=await import('./useQuoteOnlyStream');return R5_CODES.filter(code=>quoteLookupErrorFor(s.getSnapshot(),code)!=null);};

test('R5-1 [해제] a successful canonical query for A only releases A, not B or C',async t=>{
 const s=createQuoteOnlyStore();s.reset(R5_KEY);r5Boot(s);s.apply([r5Frame(R5_CODES[1])],'UN','open',R5_AT+1000);
 const original=globalThis.fetch;t.after(()=>{globalThis.fetch=original});const requests:string[]=[];
 globalThis.fetch=async input=>{const u=new URL(String(input),'http://fixture');requests.push(u.searchParams.get('codes')??'');return Response.json({market:'kr',source:'last-known',quote_axis:'unified',quotes:r5Rows([R5_CODES[0]]),query_failed:false});};
 applyDisplayQuoteBootstrap(s,await getLastKnownPrices([R5_CODES[0]],'kr','unified'),'kr',R5_CTX,R5_KEY);
 assert.deepEqual(requests,['005930']);
 assert.deepEqual(await r5Failed(s),['000660','035420'],'B (own trade only) and C were not in the successful canonical query');
});

test('R5-2 [목록 변경] removing C prunes only C; the remaining symbols keep their failure; a context change resets',async()=>{
 const s=createQuoteOnlyStore();s.reset(R5_KEY);r5Boot(s);s.apply([r5Frame(R5_CODES[1])],'UN','open',R5_AT+1000);
 s.reset('kr:UN:open::005930,000660');
 assert.deepEqual(await r5Failed(s),['005930','000660'],'C pruned, A and B (trade is not recovery) kept');
 s.reset('kr:UN:closed::005930,000660');assert.deepEqual(await r5Failed(s),['005930','000660'],'same market/axis/date keeps the failure');
 s.reset('kr:J:open::005930,000660');assert.deepEqual(await r5Failed(s),[],'axis change resets');
});

test('R5-3 [등록] an earlier own live trade does not exempt the symbol from a later failed query',async()=>{
 const s=createQuoteOnlyStore();s.reset(R5_KEY);s.apply([r5Frame(R5_CODES[0])],'UN','open',R5_AT+1000);r5Boot(s);
 assert.deepEqual(await r5Failed(s),R5_CODES);
 s.apply([r5Frame(R5_CODES[0],2)],'UN','open',R5_AT+2000);
 assert.deepEqual(await r5Failed(s),R5_CODES,'a later own trade does not release it either');
});

test('R5-4 [해제] neither a price-only own frame nor an actual own trade releases the failure',async()=>{
 const {toKrQuoteFrame}=await import('./kr');
 // 저장 선행값이 없는 실패(검수 반례 empty-predecessor) — 가격 전용 프레임이 화면 값으로 채택되는 경우.
 const s=createQuoteOnlyStore();s.reset(R5_KEY);r5Boot(s,[]);
 const f=toKrQuoteFrame({code:R5_CODES[0],price:101,feed_mode:'unified',present:true,recv_ts:R5_AT+1000} as never)!;
 assert.equal(f.tradeTs,null);assert.equal(f.tradeVolume,0);
 assert.deepEqual(s.apply([f],'UN','open',R5_AT+1000).map(x=>x.code),['005930'],'the price is still displayed');
 assert.deepEqual(await r5Failed(s),R5_CODES,'but the failure stays');
 s.apply([r5Frame(R5_CODES[0],2)],'UN','open',R5_AT+2000);
 assert.deepEqual(await r5Failed(s),R5_CODES,'an actual own trade does not release it either');
});

test('R6 notice is a fixed wording while a value is displayed: stored → live display changes nothing; no value → delay; success clears once',async()=>{
 const {quoteLookupErrorFor}=await import('./useQuoteOnlyStream');const {quoteLookupNotice}=await import('./quote-display-time');
 const s=createQuoteOnlyStore();s.reset(R5_KEY);
 const seen:(string|null)[]=[];const note=()=>{const snap=s.getSnapshot();const n=quoteLookupNotice(quoteLookupErrorFor(snap,'005930'),snap.displayByCode?.['005930']??snap.byCode['005930']);if(seen.at(-1)!==n)seen.push(n);};
 const stored={market:'kr' as const,source:'last-known',quote_axis:'unified' as const,quotes:r5Rows(),stored_only:true as const,requested_codes:R5_CODES};
 const failedCanonical={market:'kr' as const,source:'last-known',quote_axis:'unified' as const,quotes:r5Rows(),query_failed:true,requested_codes:R5_CODES};
 applyDisplayQuoteBootstrap(s,stored,'kr',R5_CTX,R5_KEY);note();
 applyDisplayQuoteBootstrap(s,failedCanonical,'kr',R5_CTX,R5_KEY);note();
 // 선택 종목 실시간 체결이 이어지고, 저장값 조회·실패 정식 조회가 30초마다 사이사이 돈다.
 for(let i=1;i<=6;i++){
  s.apply([r5Frame('005930',i)],'UN','open',R5_AT+i*1000);note();
  if(i%2===0){applyDisplayQuoteBootstrap(s,stored,'kr',R5_CTX,R5_KEY);note();applyDisplayQuoteBootstrap(s,failedCanonical,'kr',R5_CTX,R5_KEY);note();}
 }
 assert.deepEqual(seen,[null,'시세 조회 실패']);
 // 표시할 값이 없는 종목은 지연 계열.
 assert.equal(quoteLookupNotice('시세 조회 실패 — 마지막 저장값을 표시 중',null),'시세 조회 지연');
 applyDisplayQuoteBootstrap(s,{...failedCanonical,query_failed:false},'kr',R5_CTX,R5_KEY);note();
 assert.deepEqual(seen.slice(2),[null]);
});

test('R6-1 repro 1: 45s trades + minute-bar observations in the controller order (choose → chart observation → choose → notice) never change the notice; recovery once',async()=>{
 const {quoteLookupErrorFor}=await import('./useQuoteOnlyStream');
 const {chooseDisplayedQuote,chartQuoteObservation,quoteLookupNotice,displayedQuoteSourceLabel}=await import('./quote-display-time');
 const at=Date.parse('2026-11-12T01:05:00Z'),A='005930',key='kr:UN:open:2026-11-12:'+A,ctx={axis:'UN' as const,state:'open' as const,tradingDate:'2026-11-12'};
 const authority={market:'kr',exchange:'UN',state:'open',trading_date:'2026-11-12'} as never;
 const rows=[{kind:'snapshot' as const,market:'kr' as const,symbol:A,quote_axis:'unified' as const,price:100,source:'feed_snapshot',price_date:'2026-11-12',quoted_at:new Date(at-60_000).toISOString(),observed_at:new Date(at-60_000).toISOString(),durable_at:new Date(at-60_000).toISOString(),stale_reason:'last_known_snapshot',requested_axis:'unified',requested_axis_open:true,requested_axis_date:'2026-11-12'}];
 const resp=(failed:boolean,extra:Record<string,unknown>={})=>({market:'kr' as const,source:'last-known',quote_axis:'unified' as const,quotes:rows,query_failed:failed,requested_codes:[A],...extra}) as never;
 const s=createQuoteOnlyStore(()=>authority);s.reset(key);
 applyDisplayQuoteBootstrap(s,resp(false,{stored_only:true}),'kr',ctx,key);applyDisplayQuoteBootstrap(s,resp(true),'kr',ctx,key);
 const overlayAt=(barStartSec:number,observedMs:number,close:number)=>({candles:[{time:barStartSec,open:100,high:close,low:99,close,volume:7,marketSession:'UN'}],candleAxis:'UN',
  candleAuthority:{state:'forming',currentBarTs:barStartSec,expectedBucket:'',stateAsOf:new Date(observedMs).toISOString(),retryAt:'',source:'fixture',tradingDate:'2026-11-12',expectedSourceAxis:'UN',liveLegOutcome:'bars',liveLegRows:1,skippedReason:'',providerErrorClass:'',providerErrorMessage:'',finality:'forming'}});
 const shown=(overlay:unknown,now:number)=>{const snap=s.getSnapshot();
  const base=chooseDisplayedQuote(snap.displayByCode?.[A]??snap.byCode[A],undefined,'kr','UN',60_000,snap.byCode[A],now,authority);
  const chart=overlay?chartQuoteObservation(overlay as never,'1m',A,'UN',base,'kr'):null;
  const q=chooseDisplayedQuote(base,undefined,'kr','UN',60_000,chart,now,authority);
  return {notice:quoteLookupNotice(quoteLookupErrorFor(snap,A),q),label:displayedQuoteSourceLabel(q,undefined,'kr','UN')};};
 const trail:{notice:string|null;label:string|null}[]=[];
 for(let i=1;i<=4;i++){
  const tradeMs=at+i*45_000,cell=Math.floor(tradeMs/60_000)*60;
  s.apply([{code:A,price:100+i,change:1,changeRate:1,axis:'UN',tradeTs:tradeMs/1000,tradeTime:'10:05:00',tradeVolume:3,accVolume:10+i,ts:tradeMs,tradingDate:'2026-11-12',priceBasis:null,open:100,high:101,low:99,strength:null} as never],'UN','open',tradeMs);
  trail.push(shown(overlayAt(cell,tradeMs+1000,100+i),tradeMs+1000));
  trail.push(shown(overlayAt(cell,tradeMs+24_000,100+i),tradeMs+25_000));
 }
 // 표시 값(출처 줄 앞부분)은 체결과 1분봉 관측 사이를 오가지만(기존 표시 규칙, 별도 건) 안내 문구는 하나다.
 assert.ok(new Set(trail.map(x=>x.label?.split(' · ')[0])).size>1,'the reproduction really alternates the displayed value kind: '+JSON.stringify(trail.map(x=>x.label)));
 assert.deepEqual([...new Set(trail.map(x=>x.notice))],['시세 조회 실패']);
 applyDisplayQuoteBootstrap(s,resp(false),'kr',ctx,key);
 assert.equal(shown(overlayAt(Math.floor((at+200_000)/60_000)*60,at+200_000,105),at+201_000).notice,null);
});
