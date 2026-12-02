import "@/test-support/network-isolation";
import test from 'node:test';
import assert from 'node:assert/strict';
import {toLastKnownQuoteSnapshot} from './stream';
import {createQuoteOnlyStore} from './useQuoteOnlyStream';
import {chooseDeskDisplayedQuote} from '../useDeskController';
import {displayedQuoteSourceLabel} from './quote-display-time';
import {toKrQuoteFrame} from './kr';
const now=Date.parse('2026-11-12T08:32:35Z');
function fallback(code='000660'){
 return toLastKnownQuoteSnapshot({market:'kr',symbol:code,quote_axis:'unified',kind:'snapshot',source:'feed_snapshot',price:1254000,price_date:'2026-11-12',quoted_at:'2026-11-12T06:30:11Z',observed_at:null,durable_at:null,stale_reason:'axis_source_stopped_before_close',requested_axis:'krx',requested_axis_open:false,requested_axis_date:'2026-11-12',requested_axis_incomplete:true,requested_axis_end_at:'2026-11-12T06:30:00Z',requested_axis_fallback_before:'2026-11-12T06:40:00Z'},'kr')!;
}
test('selected header and watchlist rows reject captured unified close and recover an actual KRX close',()=>{
 const store=createQuoteOnlyStore(),key='kr:J:closed:2026-11-12:000660,005930';store.reset(key,60000);
 for(const code of ['000660','005930']){
  const close=fallback(code);
  const stale={...close,axis:'J' as const,requestedAxisIncomplete:undefined,requestedAxisEnd:undefined,requestedAxisFallbackBefore:undefined,price:1292000,source:'minute_close',quotedAt:null,basisStart:Date.parse('2026-11-12T01:54:00Z'),basisEnd:Date.parse('2026-11-12T01:57:00Z')};
  store.applySnapshots([stale],'J','open',key);
  store.applySnapshots([close],'J','open',key);
  const newer=toKrQuoteFrame({code,price:1251000,feed_mode:'unified',date:'20261112',trade_time:'173230',tz:'Asia/Seoul',recv_ts:now})!;
  store.apply([newer],'J','open',now);
  const row=store.getSnapshot().displayByCode![code];
  assert.equal(row.price,1292000);
  assert.equal(row.quotedAt,null);
  assert.equal(chooseDeskDisplayedQuote(close,undefined,'kr','J',60000,undefined,now),null);
  // A recovered axis close carries its own price and original clock.
  const recovered={...stale,price:1254000,source:'feed_snapshot',quotedAt:Date.parse('2026-11-12T06:30:11Z'),basisStart:undefined,basisEnd:undefined};
  store.applySnapshots([recovered],'J','open',key);
  const shown=chooseDeskDisplayedQuote(store.getSnapshot().displayByCode![code],undefined,'kr','J',60000,stale,now)!;
  assert.equal(shown.axis,'J');
  assert.equal(shown.price,1254000);
  assert.match(displayedQuoteSourceLabel(shown,undefined,'kr','J')!,/15:30:11/);
 }
});
