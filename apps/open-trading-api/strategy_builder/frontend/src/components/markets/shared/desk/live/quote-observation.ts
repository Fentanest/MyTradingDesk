import type {DeskLiveAxis,DeskLiveQuoteSnapshot} from './types';
import {DESK_HTTP_TIMEOUT_MS} from './request-timeout';

export function quoteObservationTime(q:DeskLiveQuoteSnapshot):number {
 return q.quotedAt??((q.basisStart!=null||q.source==='daily_observation')?q.cacheObservedAt:null)??q.basisStart??0;
}
export function quoteObservationFresh(q:DeskLiveQuoteSnapshot,now:number,pollMs:number):boolean {
 let at=quoteObservationTime(q),window=DESK_HTTP_TIMEOUT_MS;
 if(q.basisStart!=null||q.source==='daily_observation'){
  window+=q.pollIntervalMs??pollMs;
  if(q.cacheObservedAt!=null)at=q.cacheObservedAt;
 }
 return at>0&&at<=now+5000&&now-at<=window;
}
/** Source cadence is an adapter input, never a new freshness setting. */
export function preferQuoteObservation(candidate:DeskLiveQuoteSnapshot,current:DeskLiveQuoteSnapshot,axis:DeskLiveAxis|null,pollMs:number,now:number):boolean|null {
 const a=quoteObservationFresh(candidate,now,pollMs),b=quoteObservationFresh(current,now,pollMs);
 if(a!==b)return a;
 if(a&&b&&candidate.priceDate!==current.priceDate)return candidate.priceDate>current.priceDate;
 if((candidate.axis===axis)!==(current.axis===axis))return candidate.axis===axis;
 if(a&&b&&candidate.axis===current.axis&&(candidate.quotedAt!=null)!==(current.quotedAt!=null))return candidate.quotedAt!=null;
 if(candidate.priceDate===current.priceDate&&(candidate.source==='daily_observation'&&candidate.cacheObservedAt!=null||current.source==='daily_observation'&&current.cacheObservedAt!=null||a&&b&&candidate.basisStart!=null&&current.basisStart!=null)){
  const at=quoteObservationTime(candidate),bt=quoteObservationTime(current);if(at!==bt)return at>bt;
 }
 return null;
}
