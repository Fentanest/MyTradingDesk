import "@/test-support/network-isolation";
import assert from 'node:assert/strict';
import test from 'node:test';
import {toLastKnownQuoteSnapshot} from './stream';
import {toUsQuoteFrame} from './us';
import {createQuoteOnlyStore} from './useQuoteOnlyStream';
import {chooseDisplayedQuote,displayedQuoteSourceLabel} from './quote-display-time';
import {withQuoteReference} from './quote-observation';
const now=Date.parse('2026-11-12T01:01:05Z');
const wire={kind:'snapshot' as const,market:'us' as const,symbol:'AAPL',quote_axis:'daytime' as const,price:356.01,source:'feed_snapshot',price_date:'2026-11-11',quoted_at:'2026-11-12T01:01:00Z',observed_at:null,durable_at:null,stale_reason:'',reference_trading_date:'2026-11-12',previous_close:355.53,previous_close_date:'2026-11-11',change:0.48,change_pct:0.48/355.53*100,requested_axis:'daytime',requested_axis_open:true,requested_axis_date:'2026-11-12'};
const raw={code:'AAPL',market:'us-nasdaq',session_code:'daytime',date:'20261111',trade_time:'200100',kor_date:'20261112',kor_time:'100100',tz:'America/New_York',price:356.01,change:7.51,change_pct:2.15,recv_ts:now};
test('a polled daytime price uses the server-selected 11/11 regular close and keeps its original ET clock',()=>{
 const server=toLastKnownQuoteSnapshot(wire,'us')!;
 const selected=chooseDisplayedQuote(server,{code:'AAPL',name:'Apple',price:356.01,rate:2.15,quoteFrame:raw},'us','daytime',180000,undefined,now)!;
 assert.equal(selected.price,356.01);assert.equal(selected.previousClose,355.53);assert.equal(selected.previousCloseDate,'2026-11-11');assert.equal(selected.referenceTradingDate,'2026-11-12');
 assert.ok(Math.abs(selected.changeRate!-0.48/355.53*100)<1e-12);assert.notEqual(selected.changeRate,2.15);
 assert.match(displayedQuoteSourceLabel(selected,undefined,'us','daytime')!,/2026\. 11\. 11\. 20:01:00 ET/);
});
test('native SSE display rates keep that reference while the event owner retains its original publisher fields',t=>{
 t.mock.method(Date,'now',()=>now);const store=createQuoteOnlyStore(),key='us:daytime:open:2026-11-12:AAPL';store.reset(key,180000);
 store.applySnapshots([toLastKnownQuoteSnapshot(wire,'us')!],'daytime','open',key);
 const frame=toUsQuoteFrame(raw)!;store.apply([frame],'daytime','open',now);
 assert.equal(store.getSnapshot().byCode.AAPL.changeRate,2.15);
 const display=store.getSnapshot().displayByCode!.AAPL;assert.equal(display.ts,0);assert.ok(Math.abs(display.changeRate!-0.48/355.53*100)<1e-12);assert.equal(display.quotedAt,Date.parse(wire.quoted_at));
 const price=withQuoteReference({...display,price:357,previousClose:undefined,referenceTradingDate:undefined},display);assert.ok(Math.abs(price.changeRate!-(357-355.53)/355.53*100)<1e-12);
});
test('a same-trade correction installs reference metadata even when its original display date differs',()=>{
 const server=toLastKnownQuoteSnapshot(wire,'us')!;const old={...server,referenceTradingDate:undefined,previousClose:348.5,changeRate:2.15};
 const result=withQuoteReference(old,server);assert.equal(result.previousClose,355.53);assert.equal(result.priceDate,'2026-11-11');assert.equal(result.quotedAt,old.quotedAt);
 const unknown={...server,previousClose:null};assert.equal(withQuoteReference(server,unknown).previousClose,355.53);
});
test('a new daytime trading date cannot reuse yesterday reference or an unverified publisher percent',()=>{
 const server=toLastKnownQuoteSnapshot(wire,'us')!;const next={...server,tradingDate:'2026-11-13',referenceTradingDate:undefined,previousClose:348.5,changeRate:2.15,quotedAt:now+86400000};
 const result=withQuoteReference(next,server);assert.equal(result.previousClose,null);assert.equal(result.changeRate,null);assert.equal(result.priceDate,next.priceDate);assert.equal(result.quotedAt,next.quotedAt);
});

test('KR NXT publisher delta stays +8.51 even when server regular reference differs',()=>{
 const server={...toLastKnownQuoteSnapshot(wire,'us')!,code:'000660',axis:'NX' as const,price:1300000,referenceTradingDate:'2026-11-12',previousClose:1212000,change:88000,changeRate:88000/1212000*100};
 const native={...server,kind:'live_tick' as const,ts:now,previousClose:1198000,change:102000,changeRate:8.51,referenceTradingDate:undefined};
 const result=withQuoteReference(native,server);
 assert.strictEqual(result,native);assert.equal(result.previousClose,1198000);assert.equal(result.change,102000);assert.equal(result.changeRate,8.51);
});
test('US other sessions retain publisher delta',()=>{
 const server=toLastKnownQuoteSnapshot(wire,'us')!;
 for(const axis of ['premarket','regular','after'] as const){
  const native={...server,axis,priceDate:'2026-11-12',quotedAt:Date.parse('2026-11-12T07:01:00Z'),previousClose:348.5,change:7.51,changeRate:2.15,referenceTradingDate:undefined};
  assert.strictEqual(withQuoteReference(native,server),native);
 }
});

for(const [date,clock,iso] of [
 ['2026-11-11','20:01','2026-11-12T01:01:00Z'],['2026-11-11','23:59','2026-11-12T04:59:00Z'],
 ['2026-11-12','00:01','2026-11-12T05:01:00Z'],['2026-11-12','03:59','2026-11-12T08:59:00Z'],
])test(`daytime ${clock} ET display and server keep the same regular-close basis`,()=>{
 const server=toLastKnownQuoteSnapshot({...wire,price_date:date,quoted_at:iso},'us')!;
 const native={...server,kind:'live_tick' as const,ts:Date.parse(iso)+100,referenceTradingDate:undefined,previousClose:348.5,change:7.51,changeRate:2.15};
 const shown=withQuoteReference(native,server);
 assert.equal(shown.previousClose,355.53);assert.equal(shown.previousCloseDate,'2026-11-11');
 assert.ok(Math.abs(shown.changeRate!-(356.01-355.53)/355.53*100)<1e-12);
 assert.equal(shown.price,native.price);assert.equal(shown.quotedAt,native.quotedAt);
 assert.equal(native.changeRate,2.15);
});
