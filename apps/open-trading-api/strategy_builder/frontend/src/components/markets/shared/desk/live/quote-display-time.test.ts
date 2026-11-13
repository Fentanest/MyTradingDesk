import "@/test-support/network-isolation";
import assert from 'node:assert/strict';
import test from 'node:test';
import {displayedQuoteSourceLabel} from './quote-display-time';
import {toLastKnownQuoteSnapshot} from './stream';

test('polled KR/US prices always retain the original native trade clock across repeated retrievals',()=>{
 const cases=[{market:'kr' as const,code:'000660',axis:'UN' as const,price:1290000,frame:{market:'kospi',feed_mode:'unified',date:'20261111',trade_time:'195959',tz:'Asia/Seoul'},time:'19:59:59',zone:'KST'},
 {market:'us' as const,code:'AAPL',axis:'after' as const,price:355.99,frame:{market:'us-nasdaq',session_code:'after',date:'20261111',trade_time:'165952',kor_date:'20261112',kor_time:'065952',tz:'America/New_York'},time:'16:59:52',zone:'ET'}];
 for(const c of cases){const labels=[];for(const recv of [1794434395775,1794438060000,1794438065000]){const item={code:c.code,price:c.price,quoteFrame:{...c.frame,code:c.code,price:c.price,present:true,recv_ts:recv}};const original=structuredClone(item);const label=displayedQuoteSourceLabel(null,item,c.market,c.axis)!;labels.push(label);assert.match(label,new RegExp(c.time));assert.match(label,new RegExp(c.zone));assert.deepEqual(item,original)}assert.equal(new Set(labels).size,1)}
});
test('the clock follows the displayed snapshot owner and never borrows a polled or retrieval clock',()=>{
 const snapshot=toLastKnownQuoteSnapshot({kind:'snapshot',market:'us',symbol:'AAPL',quote_axis:'after',price:355.83,source:'feed_snapshot',price_date:'2026-11-11',quoted_at:'2026-11-11T21:01:00Z',observed_at:'2026-11-11T23:01:00Z',durable_at:'2026-11-11T23:01:00Z',stale_reason:'last_known_snapshot'},'us')!;
 const polled={code:'AAPL',price:355.99,quoteFrame:{code:'AAPL',price:355.99,market:'us-nasdaq',session_code:'after',date:'20261111',trade_time:'165952',kor_date:'20261112',kor_time:'065952',tz:'America/New_York'}};
 assert.match(displayedQuoteSourceLabel(snapshot,polled,'us','after')!,/16:01:00/);
 assert.match(displayedQuoteSourceLabel(null,polled,'us','after')!,/16:59:52/);
 assert.match(displayedQuoteSourceLabel(null,{code:'AAPL',price:355.99},'us','after')!,/시각 미제공/);
 assert.equal(displayedQuoteSourceLabel(null,{code:'AAPL',price:null},'us','after'),null);
});
