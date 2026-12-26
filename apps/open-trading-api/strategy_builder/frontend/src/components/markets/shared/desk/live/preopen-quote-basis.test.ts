import "@/test-support/network-isolation";
import assert from 'node:assert/strict';
import test from 'node:test';
import {toLastKnownQuoteSnapshot} from './stream';
import {createQuoteOnlyStore,quoteSourceLabel} from './useQuoteOnlyStream';
import {decodeLastKnownPrices,type LastKnownPriceQuote} from '@/lib/api/market';
const raw=(patch:Partial<LastKnownPriceQuote>={}):LastKnownPriceQuote=>({kind:'snapshot',market:'kr',symbol:'000660',quote_axis:'krx',price:1291000,change:79000,change_pct:79000/1212000*100,source:'minute_close',price_date:'2026-11-11',quoted_at:null,observed_at:null,durable_at:null,stale_reason:'last_traded_bar',basis_start:'2026-11-11T10:57:00Z',basis_end:'2026-11-11T11:00:00Z',basis_session:'after',...patch});
test('a retained after-hours bar keeps its own interval and never becomes a trade event',()=>{
 for(const [market,code,axis,at] of [['kr','000660','krx','2026-11-11T10:57:00Z'],['us','AAPL','after','2026-11-12T00:57:00Z']] as const){
  const quote=toLastKnownQuoteSnapshot(raw({market,symbol:code,quote_axis:axis,basis_start:at,basis_end:new Date(Date.parse(at)+180000).toISOString()}),market)!;
  assert.equal(quote.ts,0);assert.equal(quote.quotedAt,null);assert.equal(quote.basisStart,Date.parse(at));
  const label=quoteSourceLabel(quote,market)!;assert.match(label,/장후 체결/);assert.match(label,/3분봉 수신값/);assert.match(label,/19:57:00/);
 }
});
test('bar, dated daily and native trade snapshots share chronological selection without flicker',()=>{
 const store=createQuoteOnlyStore(),key='kr:J:closed::000660';store.reset(key);
 const bar=toLastKnownQuoteSnapshot(raw(),'kr')!;store.applySnapshots([bar],'J','closed',key);
 const daily=toLastKnownQuoteSnapshot(raw({source:'daily_close',price:1277000,basis_start:null,basis_end:null,basis_session:undefined}),'kr')!;
 store.applySnapshots([daily],'J','closed',key);assert.equal(store.getSnapshot().byCode['000660'].price,1291000);
 const native=(at:string,price:number)=>toLastKnownQuoteSnapshot(raw({source:'feed_snapshot',quoted_at:at,price,strength:114.73,basis_start:null,basis_end:null,basis_session:undefined}),'kr')!;
 store.applySnapshots([native('2026-11-11T10:58:00Z',1280000)],'J','closed',key);assert.equal(store.getSnapshot().byCode['000660'].price,1280000);
 store.applySnapshots([native('2026-11-11T10:59:59Z',1291000)],'J','closed',key);assert.equal(store.getSnapshot().byCode['000660'].strength,114.73);assert.match(quoteSourceLabel(store.getSnapshot().byCode['000660'],'kr')!,/19:59:59/);
 store.applySnapshots([bar],'J','closed',key);assert.equal(store.getSnapshot().byCode['000660'].source,'feed_snapshot');
 store.applySnapshots([native('2026-11-11T11:01:00Z',1300000)],'J','closed',key);assert.equal(store.getSnapshot().byCode['000660'].price,1300000);assert.equal(store.getSnapshot().byCode['000660'].ts,0);
});
test('optional bar interval metadata is validated without weakening the eleven required fields',()=>{
 const wire={source:'retained',market:'kr',quote_axis:'krx',quotes:[raw()]};assert.equal(decodeLastKnownPrices(wire).quotes[0].basis_session,'after');
 assert.throws(()=>decodeLastKnownPrices({...wire,quotes:[raw({basis_start:42 as unknown as string})]}),/11필드/);
});
