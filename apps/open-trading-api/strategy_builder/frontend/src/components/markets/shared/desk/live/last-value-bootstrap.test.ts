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
 const original=globalThis.fetch;t.after(()=>{globalThis.fetch=original});let read='';
 globalThis.fetch=async input=>{read=String(input);return new Response(JSON.stringify({source:'last-known',market:'kr',quote_axis:'unified',quotes:[{kind:'snapshot',market:'kr',symbol:'005930',quote_axis:'unified',price:1290000,change:78000,change_pct:6.44,source:'feed_snapshot',price_date:'2026-11-11',quoted_at:'2026-11-11T10:59:59Z',observed_at:'2026-11-11T10:59:59Z',durable_at:'2026-11-11T10:59:59Z',stale_reason:'last_known_snapshot'}]}))};
 const response=await getLastKnownPrices(['005930'],'kr','unified',{storedOnly:true});assert.match(read,/include_stale=true/);assert.match(read,/stored_only=true/);
 const store=createQuoteOnlyStore(),key='kr:UN:open::005930';store.reset(key);
 const seen:(string|null)[]=[];for(let i=0;i<3;i++){applyDisplayQuoteBootstrap(store,{...response,query_failed:true},'kr',{axis:'UN',state:null,tradingDate:null},key);seen.push(store.getSnapshot().error);}
 assert.equal(store.getSnapshot().byCode['005930'].price,1290000);
 // 값은 그대로, 실패 사실은 숨기지 않고 주기마다 같은 문구(깜빡임 없음)로 보인다.
 assert.deepEqual(seen,Array(3).fill('시세 조회 실패 — 마지막 저장값을 표시 중'));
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
