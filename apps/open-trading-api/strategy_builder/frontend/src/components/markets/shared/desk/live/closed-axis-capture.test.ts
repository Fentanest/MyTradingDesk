import "@/test-support/network-isolation";
import test from 'node:test';
import assert from 'node:assert/strict';
import {toLastKnownQuoteSnapshot} from './stream';
import {createQuoteOnlyStore} from './useQuoteOnlyStream';
import {chooseDisplayedQuote,displayedQuoteSourceLabel} from './quote-display-time';
import {toKrQuoteFrame} from './kr';
const now=Date.parse('2026-11-12T08:32:35Z');
function fallback(code='000660'){
 return toLastKnownQuoteSnapshot({market:'kr',symbol:code,quote_axis:'unified',kind:'snapshot',source:'feed_snapshot',price:1254000,price_date:'2026-11-12',quoted_at:'2026-11-12T06:30:11Z',observed_at:null,durable_at:null,stale_reason:'axis_source_stopped_before_close',requested_axis:'krx',requested_axis_open:false,requested_axis_date:'2026-11-12',requested_axis_incomplete:true,requested_axis_end_at:'2026-11-12T06:30:00Z',requested_axis_fallback_before:'2026-11-12T06:40:00Z'},'kr')!;
}
test('selected header and all watchlist rows retain captured 15:30:11 close against late unified frames and stale own-axis charts',()=>{
 const store=createQuoteOnlyStore(),key='kr:J:closed:2026-11-12:000660,005930';store.reset(key,60000);
 for(const code of ['000660','005930']){
  const close=fallback(code);
  const stale={...close,axis:'J' as const,requestedAxisIncomplete:undefined,requestedAxisEnd:undefined,requestedAxisFallbackBefore:undefined,price:1292000,source:'minute_close',quotedAt:null,basisStart:Date.parse('2026-11-12T01:54:00Z'),basisEnd:Date.parse('2026-11-12T01:57:00Z')};
  store.applySnapshots([stale],'J','open',key);
  store.applySnapshots([close],'J','open',key);
  const newer=toKrQuoteFrame({code,price:1251000,feed_mode:'unified',date:'20261112',trade_time:'173230',tz:'Asia/Seoul',recv_ts:now})!;
  store.apply([newer],'J','open',now);
  const row=store.getSnapshot().displayByCode![code];assert.equal(row.price,1254000);assert.equal(row.quotedAt,Date.parse('2026-11-12T06:30:11Z'));
  const daily={...stale,source:'daily_observation',basisStart:undefined,basisEnd:undefined,cacheObservedAt:now,staleReason:'chart_observation'};
  for(const chart of [stale,daily]){const header=chooseDisplayedQuote(row,undefined,'kr','J',60000,chart,now)!;assert.equal(header.price,1254000);assert.equal(displayedQuoteSourceLabel(header,undefined,'kr','J'),'통합 체결 · 15:30:11')}
  // A real recovered axis close heals the display; a chart validation clock cannot.
  const recovered={...stale,price:1254000,source:'feed_snapshot',quotedAt:Date.parse('2026-11-12T06:30:11Z'),basisStart:undefined,basisEnd:undefined};
  store.applySnapshots([recovered],'J','open',key);assert.equal(store.getSnapshot().displayByCode![code].axis,'J');
 }
});
