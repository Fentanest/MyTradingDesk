import type {DeskLiveAxis,DeskLiveQuoteSnapshot} from './types';
import {usSessionAt} from '@/components/markets/shared/us-session';
import {describeMarketStatus,formatApiDate} from '@/lib/markets/domestic-market-time';
import {DESK_HTTP_TIMEOUT_MS} from './request-timeout';

/** Backend proof is bound to the requested axis; the existing KR header
 * classifier also vetoes a flag retained across a regular/after-hours boundary. */
export function quoteFallbackWindowOpen(axis:DeskLiveAxis|null,now:number):boolean{
 if(axis==='J'||axis==='NX'||axis==='UN'){
  const state=describeMarketStatus(new Date(now));
  return axis==='J'?state.regularOpen:axis==='NX'?state.nxtOpen:state.regularOpen||state.nxtOpen;
 }
 return axis!=null;
}
export function quoteFallbackAllowed(axis:DeskLiveAxis|null,proof:Pick<DeskLiveQuoteSnapshot,'requestedAxis'|'requestedAxisOpen'|'requestedAxisDate'>|null|undefined,now:number):boolean{
 if(!axis||proof?.requestedAxis!==axis||proof.requestedAxisOpen!==true)return false;
 const date=axis==='J'||axis==='NX'||axis==='UN'?formatApiDate(new Date(now)).replace(/^(\d{4})(\d{2})(\d{2})$/,'$1-$2-$3'):usSessionAt(new Date(now)).tradingDate;
 return proof.requestedAxisDate===date&&quoteFallbackWindowOpen(axis,now);
}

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
export function preferQuoteObservation(candidate:DeskLiveQuoteSnapshot,current:DeskLiveQuoteSnapshot,axis:DeskLiveAxis|null,pollMs:number,now:number,continuous=false):boolean|null {
 if(!continuous){if((candidate.axis===axis)!==(current.axis===axis))return candidate.axis===axis;return null;}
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

/** 실자료에서 자정 뒤에도 주간거래 대비 기준이 전일 정규종가와 다름을 확인했다.
 * 서버와 같이 daytime의 정규종가 기준만 교정하며 다른 축은 원문을 보존한다. */
export function withQuoteReference(price:DeskLiveQuoteSnapshot,reference?:DeskLiveQuoteSnapshot|null):DeskLiveQuoteSnapshot{
 if(price.axis!=='daytime'||price.quotedAt==null)return price;
 const session=usSessionAt(new Date(price.quotedAt));
 if(session.code!=='daytime')return price;
 const sameTrade=reference?.code===price.code&&price.quotedAt!=null&&price.quotedAt===reference.quotedAt;
 const day=price.referenceTradingDate??(sameTrade?reference?.referenceTradingDate:price.tradingDate);
 let basis=reference?.referenceTradingDate===day?reference:price.referenceTradingDate?price:null;
 if(!basis?.referenceTradingDate)return price.axis==='daytime'?{...price,previousClose:null,change:null,changeRate:null}:price;
 if(!(basis.previousClose!=null&&basis.previousClose>0)&&price.referenceTradingDate===basis.referenceTradingDate&&price.previousClose!=null&&price.previousClose>0)basis=price;
 const previous=basis.previousClose!=null&&Number.isFinite(basis.previousClose)&&basis.previousClose>0?basis.previousClose:null;
 const change=previous==null?null:price.price-previous;
 return {...price,referenceTradingDate:basis.referenceTradingDate,previousClose:previous,previousCloseDate:basis.previousCloseDate,change,changeRate:change!=null&&previous?change/previous*100:null};
}
