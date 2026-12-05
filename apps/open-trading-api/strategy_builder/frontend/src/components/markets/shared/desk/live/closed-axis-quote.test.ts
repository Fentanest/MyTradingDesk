import "@/test-support/network-isolation";
import test from 'node:test';
import assert from 'node:assert/strict';
import {quoteFallbackAllowed,quoteFallbackWindowOpen,preferQuoteObservation} from './quote-observation';
import {chooseDisplayedQuote,displayedQuoteSourceLabel} from './quote-display-time';
import type {SessionAuthority} from '@/lib/api/session-authority';
import type {DeskLiveAxis,DeskLiveQuoteSnapshot} from './types';
function quote(axis:DeskLiveAxis,price:number,now:number,observed:number,requested:DeskLiveAxis,open?:boolean):DeskLiveQuoteSnapshot{
 return {kind:'snapshot',code:'000660',axis,requestedAxis:requested,requestedAxisOpen:open,requestedAxisDate:'2026-11-12',price,change:null,changeRate:null,strength:null,tradeTime:'',ts:0,tradingDate:'2026-11-12',priceDate:'2026-11-12',source:'daily_observation',cacheObservedAt:observed,quotedAt:null,observedAt:null,durableAt:null,staleReason:'',pollIntervalMs:60000};
}
/** Only the fields the fallback rule reads; the desk passes the decoded authority. */
function krAuthority(exchange:'KRX'|'NXT'|'UN',state:'open'|'closed',trading_date='2026-11-12'):Readonly<SessionAuthority>{
 return {market:'kr',exchange,state,trading_date} as unknown as SessionAuthority;
}
function usAuthority(active:'premarket'|'regular'|'after'|'daytime',state:'open'|'closed'='open',trading_date='2026-11-12'):Readonly<SessionAuthority>{
 return {market:'us',exchange:'NAS',state,active_session:state==='open'?active:null,trading_date} as unknown as SessionAuthority;
}
test('KR fallback window is the server authority, not the browser clock',()=>{
 // The browser clock says KRX regular is open (09:01 KST).
 const openNow=Date.parse('2026-11-12T09:01:00+09:00');
 const own=quote('J',1271000,openNow,openNow-57000,'J',true);
 assert.equal(quoteFallbackAllowed('J',own,openNow,krAuthority('KRX','open')),true);
 // A server holiday/closed verdict wins even when the browser clock is at regular hours.
 assert.equal(quoteFallbackAllowed('J',own,openNow,krAuthority('KRX','closed')),false);
 // Missing/expired authority closes the fallback (미확인). No browser-clock fallback.
 assert.equal(quoteFallbackAllowed('J',own,openNow),false);
 assert.equal(quoteFallbackAllowed('J',own,openNow,{state:'unavailable'} as never),false);
 assert.equal(quoteFallbackAllowed('J',own,openNow,krAuthority('NXT','open')),false);
 // The browser clock says the KRX regular session closed (15:31 KST), but the
 // server authority is still open: the authority decides.
 const closedBrowser=Date.parse('2026-11-12T15:31:00+09:00');
 assert.equal(quoteFallbackAllowed('J',own,closedBrowser,krAuthority('KRX','open')),true);
 assert.equal(quoteFallbackAllowed('J',own,closedBrowser,krAuthority('KRX','closed')),false);
 // A browser clock off by ±6 hours changes nothing while the authority is open.
 for(const drift of [-6*3600_000,6*3600_000])assert.equal(quoteFallbackAllowed('J',own,openNow+drift,krAuthority('KRX','open')),true);
 // UN is its own server authority, never a union of two browser-clock flags.
 const un={...own,requestedAxis:'UN' as const};
 assert.equal(quoteFallbackAllowed('UN',un,openNow,krAuthority('UN','open')),true);
 assert.equal(quoteFallbackAllowed('UN',un,openNow,krAuthority('UN','closed')),false);
 // A proof from another trading date stays rejected.
 assert.equal(quoteFallbackAllowed('J',{...own,requestedAxisDate:'2026-11-11'},openNow,krAuthority('KRX','open','2026-11-12')),false);
 // The preference rule receives the same server-authority verdict.
 const native={...own,axis:'UN' as const,price:1285000,source:'feed_snapshot',quotedAt:openNow-1000,cacheObservedAt:undefined};
 assert.equal(preferQuoteObservation(native,own,'J',60000,openNow,quoteFallbackAllowed('J',own,openNow,krAuthority('KRX','open'))),false);
});
test('US current-session proof and unknown proof are distinct for every requested session and source state',()=>{
 for(const active of ['premarket','regular','after','daytime',null] as const)for(const requested of ['premarket','regular','after','daytime'] as const)for(const stopped of [false,true]){
  const now=Date.parse('2026-11-13T01:51:22Z');const own=quote(requested,248,now,now-(stopped?600000:57000),requested,active===requested);
  const authority=active?usAuthority(active):undefined;
  assert.equal(quoteFallbackAllowed(requested,own,now,authority),active===requested);
  if(active){const native={...own,axis:active,price:250,source:'feed_snapshot',quotedAt:now-1000,cacheObservedAt:undefined};const result=preferQuoteObservation(native,own,requested,180000,now,quoteFallbackAllowed(requested,own,now,authority));if(active!==requested)assert.equal(result,false)}
  assert.equal(quoteFallbackAllowed(requested,{...own,requestedAxisOpen:undefined},now,authority),false);
 }
});
test('US fallback window and proof date follow the server authority, not the browser clock',()=>{
 const now=Date.parse('2026-11-13T01:51:22Z');
 const open=usAuthority('premarket');
 const proof=quote('premarket',248,now,now-1000,'premarket',true);
 assert.equal(quoteFallbackWindowOpen('premarket',now,open),true);
 assert.equal(quoteFallbackWindowOpen('regular',now,open),false);
 assert.equal(quoteFallbackWindowOpen('regular',now,usAuthority('regular','closed')),false);
 assert.equal(quoteFallbackWindowOpen('premarket',now),false);
 for(const drift of [-6*3600_000,6*3600_000])assert.equal(quoteFallbackAllowed('premarket',proof,now+drift,open),true);
 assert.equal(quoteFallbackAllowed('premarket',proof,now,usAuthority('premarket','closed')),false);
 assert.equal(quoteFallbackAllowed('premarket',{...proof,requestedAxisDate:'2026-11-11'},now,open),false);
 assert.equal(quoteFallbackAllowed('regular',{...proof,requestedAxis:'regular'},now,open),false);
});
test('the closed readout recovers its own event-owner record and never keeps an earlier integrated fallback',()=>{
 const now=Date.parse('2026-11-12T19:00:00+09:00');const ownAt=Date.parse('2026-11-12T15:30:00+09:00');
 const own={...quote('J',1271000,now,ownAt,'J',false),source:'feed_snapshot',quotedAt:ownAt,cacheObservedAt:undefined};
 const integrated={...quote('UN',1285000,now,now,'J',true),source:'feed_snapshot',quotedAt:now-10000,cacheObservedAt:undefined};
 const shown=chooseDisplayedQuote(integrated,undefined,'kr','J',60000,own,now,krAuthority('KRX','closed'))!;
 assert.equal(shown.price,1271000);assert.equal(shown.axis,'J');assert.equal(shown.quotedAt,ownAt);
 assert.match(displayedQuoteSourceLabel(shown,undefined,'kr','J')!,/15:30:00/);
 assert.doesNotMatch(displayedQuoteSourceLabel(shown,undefined,'kr','J')!,/통합 체결|18:59/);
});
test('a permission from the previous trading date cannot reopen fallback after the server moved on',()=>{
 const old=quote('J',1271000,0,0,'J',true);
 assert.equal(quoteFallbackAllowed('J',old,Date.parse('2026-11-13T09:01:00+09:00'),krAuthority('KRX','open','2026-11-13')),false);
 assert.equal(quoteFallbackAllowed('J',{...old,requestedAxisDate:undefined},Date.parse('2026-11-12T09:01:00+09:00'),krAuthority('KRX','open','2026-11-12')),false);
});
