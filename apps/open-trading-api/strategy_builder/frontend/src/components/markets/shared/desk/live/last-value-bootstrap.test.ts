import assert from 'node:assert/strict';
import test from 'node:test';
import {krDeskLiveAdapter} from './kr';
import {usDeskLiveAdapter} from './us';
import {getLastKnownPrices} from '@/lib/api/market';
import {applyDisplayQuoteBootstrap,createQuoteOnlyStore} from './useQuoteOnlyStream';

test('both membership loaders finish without a live quote/identity request',async t=>{
 const original=globalThis.fetch;t.after(()=>{globalThis.fetch=original});const calls:string[]=[];
 globalThis.fetch=async input=>{const url=String(input);calls.push(url);if(url.includes('/watchlists/domestic'))return new Response(JSON.stringify({status:'success',data:{entries:[{code:'005930',name:'삼성전자',exchange:'kospi'}]}}));if(url.includes('/watchlists/overseas'))return new Response(JSON.stringify({status:'success',data:{entries:[{symbol:'AAPL',name:'Apple',exchange:'NAS'}]}}));throw new Error('unexpected non-membership request '+url)};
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

test('last book returns without waiting for demand registration, and surfaces the query failure reason next to the stored book',async t=>{
 const {fetchLastDeskOrderbook}=await import('./orderbook');
 const original=globalThis.fetch;t.after(()=>{globalThis.fetch=original});let registered=0;
 globalThis.fetch=async input=>{const u=new URL(String(input),'http://fixture');const axis=u.searchParams.get('venue')??u.searchParams.get('session');const market=u.searchParams.get('market');return Response.json({market,quote_axis:axis,query_failed:true,orderbooks:[{stock_code:'ONE',quote_axis:axis,present:true,price_date:'2026-11-11',quoted_at:'2026-11-11T06:45:41Z',source:'feed_snapshot',ask_prices:[101],ask_volumes:[9],bid_prices:[100],bid_volumes:[6],query_failed:true}]})};
 for(const [market,session] of [['kr','UN'],['us','regular']] as const){
  const patch=await fetchLastDeskOrderbook({code:'ONE',session,timeframe:'D'},market,()=>{registered++;return new Promise(()=>{})});
  assert.equal(patch.overlay.asks?.[0].px,101);assert.equal(patch.overlay.orderbookMeta?.displayOnly,true);assert.match(patch.overlay.orderbookMeta?.error??'',/호가 조회 오류/);assert.equal(patch.partialNote,undefined);
 }
 assert.equal(registered,2);
});

test('R4-R7-OTHER-SYMBOL: another symbol\'s live frame does not clear the selected symbol\'s failed canonical lookup; its own frame does',async()=>{
 const {quoteLookupErrorFor}=await import('./useQuoteOnlyStream');const {quoteLabelWithLookupError}=await import('./quote-display-time');
 const failed='시세 조회 실패 — 마지막 저장값을 표시 중';
 const store=createQuoteOnlyStore(),key='kr:UN:open::005930,000660';store.reset(key);const at=Date.parse('2026-11-12T01:00:00Z');
 const quotes=['005930','000660'].map(symbol=>({kind:'snapshot' as const,market:'kr' as const,symbol,quote_axis:'unified' as const,price:100,source:'feed_snapshot',price_date:'2026-11-12',quoted_at:new Date(at).toISOString(),observed_at:new Date(at).toISOString(),durable_at:new Date(at).toISOString(),stale_reason:'last_known_snapshot'}));
 const ctx={axis:'UN' as const,state:'open' as const,tradingDate:null};
 applyDisplayQuoteBootstrap(store,{market:'kr',source:'last-known',quote_axis:'unified',quotes,query_failed:true},'kr',ctx,key);
 assert.equal(quoteLookupErrorFor(store.getSnapshot(),'005930'),failed);
 const frame=(code:string,s:number)=>({code,price:101,change:1,changeRate:1,axis:'UN' as const,tradeTs:at/1000+s,tradeTime:'10:00:0'+s,tradeVolume:3,accVolume:10,ts:at+s*1000,tradingDate:'2026-11-12',priceBasis:null,open:100,high:101,low:99,strength:null});
 const before=store.getSnapshot().byCode['005930'];
 // 검수 반례: 000660 체결 1건만 — 005930 값·시각 불변, 005930 의 실패 문구 유지.
 assert.deepEqual(store.apply([frame('000660',1)],'UN','open',at+1000).map(x=>x.code),['000660']);
 assert.deepEqual(store.getSnapshot().byCode['005930'],before);
 assert.equal(quoteLabelWithLookupError('005930 마지막 체결',quoteLookupErrorFor(store.getSnapshot(),'005930')),'005930 마지막 체결 · '+failed);
 // 000660 은 자기 체결로 회복 — 그 종목 문구만 사라진다. 실패가 남은 종목이 있으므로 주기 재조회 대상이다.
 assert.equal(quoteLookupErrorFor(store.getSnapshot(),'000660'),null);
 assert.deepEqual(store.getSnapshot().errorCodes,['005930']);
 const {quoteBootstrapDue}=await import('./useQuoteOnlyStream');
 assert.equal(quoteBootstrapDue(store.getSnapshot(),at+2000),true,'fresh 000660 frames must not skip the re-lookup while 005930 still failed');
 // 다음 정식 조회도 실패: 요청 대상 전부 다시 등록(과거 체결 이력으로 빼지 않는다, R5-3).
 applyDisplayQuoteBootstrap(store,{market:'kr',source:'last-known',quote_axis:'unified',quotes,query_failed:true},'kr',ctx,key);
 assert.deepEqual(store.getSnapshot().errorCodes,['005930','000660']);
 // 각 종목은 등록 뒤 자기 실제 체결로만 풀린다.
 store.apply([frame('005930',2),frame('000660',3)],'UN','open',at+3000);
 assert.equal(quoteLookupErrorFor(store.getSnapshot(),'005930'),null);assert.equal(store.getSnapshot().error,null);
 assert.equal(quoteBootstrapDue(store.getSnapshot(),at+4000),false,'no failure left and frames fresh: the existing 30s staleness rule applies');
});

// ── 종목별 시세 조회 실패 상태 계약(R5) — 검수 반례 입력 그대로 ─────────────────────────────
const R5_AT=Date.parse('2026-11-12T01:00:00Z'),R5_CODES=['005930','000660','035420'],R5_KEY='kr:UN:open::'+R5_CODES.join(','),R5_CTX={axis:'UN' as const,state:'open' as const,tradingDate:null};
const r5Rows=(list=R5_CODES,date='2026-11-12',clock:string|null=new Date(R5_AT).toISOString())=>list.map(symbol=>({kind:'snapshot' as const,market:'kr' as const,symbol,quote_axis:'unified' as const,price:100,source:'feed_snapshot',price_date:date,quoted_at:clock,observed_at:new Date(R5_AT).toISOString(),durable_at:new Date(R5_AT).toISOString(),stale_reason:'last_known_snapshot'}));
const r5Boot=(s:ReturnType<typeof createQuoteOnlyStore>,quotes=r5Rows())=>applyDisplayQuoteBootstrap(s,{market:'kr',source:'last-known',quote_axis:'unified',quotes,query_failed:true},'kr',R5_CTX,R5_KEY);
const r5Frame=(code:string,n=1)=>({code,price:101,change:1,changeRate:1,axis:'UN' as const,tradeTs:R5_AT/1000+n,tradeTime:'10:00:01',tradeVolume:3,accVolume:10,ts:R5_AT+n*1000,tradingDate:'2026-11-12',priceBasis:null,open:100,high:101,low:99,strength:null});
const r5Failed=async(s:ReturnType<typeof createQuoteOnlyStore>)=>{const {quoteLookupErrorFor}=await import('./useQuoteOnlyStream');return R5_CODES.filter(code=>quoteLookupErrorFor(s.getSnapshot(),code)!=null);};

test('R5-1 [해제 가] a successful canonical query for A only releases A, not C',async t=>{
 const s=createQuoteOnlyStore();s.reset(R5_KEY);r5Boot(s);s.apply([r5Frame(R5_CODES[1])],'UN','open',R5_AT+1000);
 const original=globalThis.fetch;t.after(()=>{globalThis.fetch=original});const requests:string[]=[];
 globalThis.fetch=async input=>{const u=new URL(String(input),'http://fixture');requests.push(u.searchParams.get('codes')??'');return Response.json({market:'kr',source:'last-known',quote_axis:'unified',quotes:r5Rows([R5_CODES[0]]),query_failed:false});};
 applyDisplayQuoteBootstrap(s,await getLastKnownPrices([R5_CODES[0]],'kr','unified'),'kr',R5_CTX,R5_KEY);
 assert.deepEqual(requests,['005930']);
 assert.deepEqual(await r5Failed(s),['035420'],'C was not in the successful canonical query');
});

test('R5-2 [목록 변경] removing C prunes only C; the remaining A keeps its failure; a context change resets',async()=>{
 const s=createQuoteOnlyStore();s.reset(R5_KEY);r5Boot(s);s.apply([r5Frame(R5_CODES[1])],'UN','open',R5_AT+1000);
 s.reset('kr:UN:open::005930,000660');
 assert.deepEqual(await r5Failed(s),['005930']);
 s.reset('kr:UN:closed::005930,000660');assert.deepEqual(await r5Failed(s),['005930'],'same market/axis/date keeps the failure');
 s.reset('kr:J:open::005930,000660');assert.deepEqual(await r5Failed(s),[],'axis change resets');
});

test('R5-3 [등록] an earlier own live trade does not exempt the symbol from a later failed query',async()=>{
 const s=createQuoteOnlyStore();s.reset(R5_KEY);s.apply([r5Frame(R5_CODES[0])],'UN','open',R5_AT+1000);r5Boot(s);
 assert.deepEqual(await r5Failed(s),R5_CODES);
});

test('R5-4 [해제 나] a price-only own frame (no trade clock, no size) is not actual-trade recovery',async()=>{
 const {toKrQuoteFrame}=await import('./kr');
 // 저장 선행값이 없는 실패(검수 반례 empty-predecessor) — 가격 전용 프레임이 화면 값으로 채택되는 경우.
 const s=createQuoteOnlyStore();s.reset(R5_KEY);r5Boot(s,[]);
 const f=toKrQuoteFrame({code:R5_CODES[0],price:101,feed_mode:'unified',present:true,recv_ts:R5_AT+1000} as never)!;
 assert.equal(f.tradeTs,null);assert.equal(f.tradeVolume,0);
 assert.deepEqual(s.apply([f],'UN','open',R5_AT+1000).map(x=>x.code),['005930'],'the price is still displayed');
 assert.deepEqual(await r5Failed(s),R5_CODES,'but the failure stays');
 s.apply([r5Frame(R5_CODES[0],2)],'UN','open',R5_AT+2000);
 assert.deepEqual(await r5Failed(s),['000660','035420'],'an actual own trade releases it');
});
