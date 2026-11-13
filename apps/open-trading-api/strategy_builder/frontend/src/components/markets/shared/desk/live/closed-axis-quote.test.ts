import "@/test-support/network-isolation";
import test from 'node:test';
import assert from 'node:assert/strict';
import {quoteFallbackAllowed,preferQuoteObservation} from './quote-observation';
import {chooseDisplayedQuote,displayedQuoteSourceLabel} from './quote-display-time';
import type {DeskLiveAxis,DeskLiveQuoteSnapshot} from './types';
function quote(axis:DeskLiveAxis,price:number,now:number,observed:number,requested:DeskLiveAxis,open?:boolean):DeskLiveQuoteSnapshot{
 return {kind:'snapshot',code:'000660',axis,requestedAxis:requested,requestedAxisOpen:open,requestedAxisDate:'2026-11-12',price,change:null,changeRate:null,strength:null,tradeTime:'',ts:0,tradingDate:'2026-11-12',priceDate:'2026-11-12',source:'daily_observation',cacheObservedAt:observed,quotedAt:null,observedAt:null,durableAt:null,staleReason:'',pollIntervalMs:60000};
}
test('KR existing header phases veto inactive-axis fallback, including a flag retained across the close',()=>{
 const cases=[['2026-11-12T09:01:00+09:00',true,true],['2026-11-12T15:31:00+09:00',false,false],['2026-11-12T16:30:00+09:00',false,true],['2026-11-12T19:00:00+09:00',false,true],['2026-11-12T20:30:00+09:00',false,false],['2026-11-13T00:01:00+09:00',false,false],['2026-11-14T12:00:00+09:00',false,false]] as const;
 for(const [at,krx,nxt] of cases){const now=Date.parse(at);for(const axis of ['J','NX','UN'] as const){
  const expected=axis==='J'?krx:axis==='NX'?nxt:krx||nxt;
  for(const stopped of [false,true]){
   const own=quote(axis,1271000,now,now-(stopped?600000:57000),axis,true);
   assert.equal(quoteFallbackAllowed(axis,own,now),expected,at+axis);
   const native={...own,axis:'UN' as const,price:1285000,source:'feed_snapshot',quotedAt:now-1000,cacheObservedAt:undefined};
   const preferred=preferQuoteObservation(native,own,axis,60000,now,quoteFallbackAllowed(axis,own,now));
   if(axis!=='UN')assert.equal(preferred,expected&&stopped,at+axis+stopped);
  }
 }}
});
test('US current-session proof and unknown proof are distinct for every requested session and source state',()=>{
 for(const active of ['premarket','regular','after','daytime',null] as const)for(const requested of ['premarket','regular','after','daytime'] as const)for(const stopped of [false,true]){
  const now=Date.parse('2026-11-12T01:51:22Z');const own=quote(requested,248,now,now-(stopped?600000:57000),requested,active===requested);
  assert.equal(quoteFallbackAllowed(requested,own,now),active===requested);
  if(active){const native={...own,axis:active,price:250,source:'feed_snapshot',quotedAt:now-1000,cacheObservedAt:undefined};const result=preferQuoteObservation(native,own,requested,180000,now,quoteFallbackAllowed(requested,own,now));if(active!==requested)assert.equal(result,false)}
  assert.equal(quoteFallbackAllowed(requested,{...own,requestedAxisOpen:undefined},now),false);
 }
});
test('the closed readout recovers its own event-owner record and never keeps an earlier integrated fallback',()=>{
 const now=Date.parse('2026-11-12T19:00:00+09:00');const ownAt=Date.parse('2026-11-12T15:30:00+09:00');
 const own={...quote('J',1271000,now,ownAt,'J',false),source:'feed_snapshot',quotedAt:ownAt,cacheObservedAt:undefined};
 const integrated={...quote('UN',1285000,now,now,'J',true),source:'feed_snapshot',quotedAt:now-10000,cacheObservedAt:undefined};
 const shown=chooseDisplayedQuote(integrated,undefined,'kr','J',60000,own,now)!;
 assert.equal(shown.price,1271000);assert.equal(shown.axis,'J');assert.equal(shown.quotedAt,ownAt);
 assert.match(displayedQuoteSourceLabel(shown,undefined,'kr','J')!,/15:30:00/);
 assert.doesNotMatch(displayedQuoteSourceLabel(shown,undefined,'kr','J')!,/통합 체결|18:59/);
});
test('a permission from the previous trading date cannot reopen fallback after midnight',()=>{
 const old=quote('J',1271000,0,0,'J',true);
 assert.equal(quoteFallbackAllowed('J',old,Date.parse('2026-11-13T09:01:00+09:00')),false);
 assert.equal(quoteFallbackAllowed('J',{...old,requestedAxisDate:undefined},Date.parse('2026-11-12T09:01:00+09:00')),false);
});
