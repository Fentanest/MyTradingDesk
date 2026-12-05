import "@/test-support/network-isolation";
import test from 'node:test';
import assert from 'node:assert/strict';
import {chooseDisplayedQuote,chartQuoteObservation,displayedQuoteSourceLabel} from './quote-display-time';
import {chooseDeskDisplayedQuote} from '../useDeskController';
import {preferQuoteObservation} from './quote-observation';
import {toLastKnownQuoteSnapshot} from './stream';
import {createQuoteOnlyStore} from './useQuoteOnlyStream';
import {toKrQuoteFrame} from './kr';
import type {DeskLiveOverlay} from './types';
const now=Date.parse('2026-11-12T01:51:22Z');
const live=(request:'krx'|'nxt'|'unified'='krx')=>toLastKnownQuoteSnapshot({requested_axis:request,requested_axis_open:true,requested_axis_date:'2026-11-12',kind:'snapshot',market:'kr',symbol:'000660',quote_axis:'unified',price:1285000,change:8000,change_pct:8000/1277000*100,previous_close:1277000,source:'feed_snapshot',price_date:'2026-11-12',quoted_at:'2026-11-12T01:51:02Z',observed_at:null,durable_at:null,stale_reason:'last_known_snapshot'},'kr')!;
function chart(axis:'J'|'NX'|'UN',observed='2026-11-12T01:50:25Z'):DeskLiveOverlay{
 const time=Date.parse('2026-11-12T00:00:00Z')/1000,price=axis==='NX'?1286000:1284000;
 return {candleAxis:axis,candles:[{time,open:1277000,high:1312000,low:1254000,close:price,volume:1187263,unsettled:true}],candleAuthority:{state:'present',currentBarTs:time,expectedBucket:'2026-11-12',stateAsOf:observed,retryAt:'',source:'KIS',tradingDate:'2026-11-12',expectedSourceAxis:axis,liveLegOutcome:'bars',liveLegRows:1,skippedReason:'',providerErrorClass:'unverified',providerErrorMessage:'insufficient_closed_history',providerFailureReason:'확정 대기',finality:'forming'}};
}
test('the selected fresh chart observation owns price, rate and clock, inside its 60s poll plus 20s request budget',()=>{
 for(const axis of ['J','NX','UN'] as const){
  const native=live(({J:'krx',NX:'nxt',UN:'unified'} as const)[axis]);const q=chartQuoteObservation(chart(axis),'D','000660',axis,native)!;
  const selected=chooseDisplayedQuote(native,undefined,'kr',axis,60000,q,now)!;
  assert.equal(selected.price,axis==='NX'?1286000:axis==='J'?1284000:1285000);
  assert.equal(selected.axis,axis);assert.equal(selected.changeRate,(selected.price-1277000)/1277000*100);
  const label=displayedQuoteSourceLabel(selected,undefined,'kr',axis)!;
  assert.match(label,axis==='UN'?/10:51:02/:/10:50:25/);
  assert.doesNotMatch(label,/19:57|09:15/);assert.equal(selected.ts,0);
 }
});
test('a stalled KRX axis retains its own actual observation despite a fresh integrated trade',()=>{
 const integrated=live();
 const native=chartQuoteObservation(chart('J','2026-11-12T00:15:10Z'),'D','000660','J')!;
 const selected=chooseDeskDisplayedQuote(integrated,undefined,'kr','J',60000,native,now)!;
 assert.equal(selected.price,1284000);assert.equal(selected.axis,'J');
 const label=displayedQuoteSourceLabel(selected,undefined,'kr','J')!;
 assert.match(label,/09:15:10/);assert.doesNotMatch(label,/통합 체결|10:51:02/);
 const placeholder=chart('J');placeholder.candles![0].volume=0;
 assert.equal(chartQuoteObservation(placeholder,'D','000660','J',native),null);
});
test('the common source cadence boundary is inclusive and a 09:15 source that stopped acquiring loses',()=>{
 for(const [axis,other] of [['J','UN'],['premarket','regular']] as const){
  const current={...live(),axis:other,quotedAt:now-1000};
  const shorter={...current,axis,source:'daily_observation',quotedAt:null,cacheObservedAt:now-57000,pollIntervalMs:30000};assert.equal(preferQuoteObservation(shorter,current,axis,60000,now,true),false);
  assert.equal(preferQuoteObservation({...shorter,pollIntervalMs:60000},current,axis,60000,now,true),true);
  for(const age of [79000,80000,81000]){const q={...current,axis,source:'daily_observation',quotedAt:null,cacheObservedAt:now-age};assert.equal(preferQuoteObservation(q,current,axis,60000,now,true),age<=80000)}
  const q={...current,axis,source:'minute_close',quotedAt:null,basisStart:Date.parse('2026-11-12T00:15:00Z'),basisEnd:Date.parse('2026-11-12T00:18:00Z'),cacheObservedAt:Date.parse('2026-11-12T00:15:10Z')};assert.equal(preferQuoteObservation(q,current,axis,60000,now,true),false);
 }
});

test('integrated observations are excluded from the KRX display and event owner',t=>{
 t.mock.method(Date,'now',()=>now);
 const authority={market:'kr',exchange:'KRX',state:'open',trading_date:'2026-11-12'} as never;
 const store=createQuoteOnlyStore(()=>authority),key='kr:J:open:2026-11-12:000660';store.reset(key,60000);
 const stale={...live(),axis:'J' as const,price:1271000,quotedAt:null,source:'minute_close',basisStart:Date.parse('2026-11-12T00:15:00Z'),basisEnd:Date.parse('2026-11-12T00:18:00Z')};
 store.applySnapshots([stale],'J','open',key);store.applySnapshots([live()],'J','open',key);
 assert.equal(store.getSnapshot().byCode['000660'].price,1271000);
 assert.equal(store.getSnapshot().displayByCode!['000660'].price,1271000);
 const native=toKrQuoteFrame({code:'000660',price:1285000,feed_mode:'unified',date:'20261112',trade_time:'105102',tz:'Asia/Seoul',recv_ts:now})!;
 store.apply([native],'J','open',now);
 assert.equal(store.getSnapshot().byCode['000660'].price,1271000);
 assert.equal(store.getSnapshot().displayByCode!['000660'].ts,0);
 const polled=chartQuoteObservation(chart('J'),'D','000660','J',live())!;
 const shown=chooseDisplayedQuote(store.getSnapshot().displayByCode!['000660'],undefined,'kr','J',60000,polled,now,authority)!;
 assert.equal(shown.price,1284000);assert.equal(shown.ts,0);assert.equal(store.getSnapshot().byCode['000660'].price,1271000);
});

test('N8 same axis/day: a bar starting after the trade beats a fresh trade; a past bar never beats a newer trade even once it lapsed; a newer daily poll beats an older trade',()=>{
 const trade={...live(),axis:'J' as const,quotedAt:now-30000,priceDate:'2026-11-12'};
 const base={...trade,quotedAt:null,source:'minute_close'};
 // fresh trade (age 1s) vs bar whose window starts after the trade → bar wins, both orders
 const t1={...trade,quotedAt:now-1000};
 const newer={...base,basisStart:now-1000+1,basisEnd:now+59000,cacheObservedAt:now-500};
 assert.equal(preferQuoteObservation(newer,t1,'J',60000,now,true),true);
 assert.equal(preferQuoteObservation(t1,newer,'J',60000,now,true),false);
 // same-minute bar (start<=trade<end) → exact trade wins
 const same={...base,basisStart:now-20000,basisEnd:now+40000,cacheObservedAt:now-500};
 assert.equal(preferQuoteObservation(same,t1,'J',60000,now,true),false);
 // bar wholly before the trade; the trade's 20s window lapsed but the bar's poll stamp is newer → trade still wins
 const expired={...trade,quotedAt:now-25000};
 const past={...base,basisStart:now-90000,basisEnd:now-30000,cacheObservedAt:now-1000};
 assert.equal(preferQuoteObservation(past,expired,'J',60000,now,true),false);
 assert.equal(preferQuoteObservation(expired,past,'J',60000,now,true),true);
 // daily observation polled after the trade beats it; polled before loses; tie → trade
 const daily=(at:number)=>({...base,source:'daily_observation',cacheObservedAt:at});
 assert.equal(preferQuoteObservation(daily(now-500),t1,'J',60000,now,true),true);
 assert.equal(preferQuoteObservation(daily(now-2000),t1,'J',60000,now,true),false);
 assert.equal(preferQuoteObservation(daily(now-1000),t1,'J',60000,now,true),false);
});
