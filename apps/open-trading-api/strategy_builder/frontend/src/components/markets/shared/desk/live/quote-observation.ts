import type {DeskLiveAxis,DeskLiveQuoteSnapshot,DeskSecondaryQuoteObservation} from './types';
import {usSessionAt} from '@/components/markets/shared/us-session';
import {formatApiDate} from '@/lib/markets/domestic-market-time';
import {krDeskSessionForExchange, type SessionAuthority} from '@/lib/api/session-authority';
import {DESK_HTTP_TIMEOUT_MS} from './request-timeout';

/** The KR fallback window is the server's current session authority. A missing or
 * expired authority closes it (미확인); the browser clock never reopens it. */
function krAuthorityWindowOpen(axis:DeskLiveAxis, authority:Readonly<SessionAuthority>|null|undefined):boolean{
 return authority?.state==='open'&&krDeskSessionForExchange(authority.exchange)===axis;
}

function usAuthorityWindowOpen(axis:DeskLiveAxis, authority:Readonly<SessionAuthority>|null|undefined):boolean{
 return authority?.state==='open'&&authority.active_session===axis;
}

/** Backend proof is bound to the requested axis; the server authority also vetoes
 * a flag retained across a regular/after-hours boundary. */
export function quoteFallbackWindowOpen(axis:DeskLiveAxis|null,now:number,authority?:Readonly<SessionAuthority>|null):boolean{
 if(axis==='J'||axis==='NX'||axis==='UN') return krAuthorityWindowOpen(axis,authority);
 if(axis==='daytime'||axis==='premarket'||axis==='regular'||axis==='after') return usAuthorityWindowOpen(axis,authority);
 return axis!=null;
}
export function quoteFallbackAllowed(axis:DeskLiveAxis|null,proof:Pick<DeskLiveQuoteSnapshot,'requestedAxis'|'requestedAxisOpen'|'requestedAxisDate'>|null|undefined,now:number,authority?:Readonly<SessionAuthority>|null):boolean{
 if(!axis||proof?.requestedAxis!==axis||proof.requestedAxisOpen!==true)return false;
 // The proof's date is a server fact; compare it with the server's current
 // trading date, never with the browser clock.
 const date=authority?.state==='open'?authority.trading_date:null;
 return date!=null&&proof.requestedAxisDate===date&&quoteFallbackWindowOpen(axis,now,authority);
}

/** Korean venue axes have independent trade and observation histories. */
export function quoteMatchesVenue(axis: DeskLiveAxis | null, quote: Pick<DeskLiveQuoteSnapshot, "axis">): boolean {
 return axis !== "J" && axis !== "NX" && axis !== "UN" || quote.axis === axis;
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
/** Only actual source/bar time can heal a source that did not reach its close. */
function reachedAxisClose(q:DeskLiveQuoteSnapshot,end:number,pollMs:number):boolean {
 // Chart validation time cannot prove a daily source reached its close.
 if(q.staleReason==='chart_observation'&&q.basisStart==null&&q.quotedAt==null)return false;
 const at=q.quotedAt??q.basisEnd??q.basisStart??q.cacheObservedAt;
 const cadence=q.basisStart!=null||q.source==='daily_observation' ? q.pollIntervalMs??pollMs : 0;
 return at!=null&&at>=end-DESK_HTTP_TIMEOUT_MS-cadence;
}
function closedAxisPreference(candidate:DeskLiveQuoteSnapshot,current:DeskLiveQuoteSnapshot,axis:DeskLiveAxis|null,pollMs:number):boolean|null{
 const proof=current.requestedAxisIncomplete&&current.requestedAxis===axis ? current
   : candidate.requestedAxisIncomplete&&candidate.requestedAxis===axis ? candidate : null;
 if(!proof||proof.requestedAxisOpen!==false||proof.requestedAxisEnd==null)return null;
 if(candidate.requestedAxisIncomplete&&candidate.requestedAxis===axis){
  return !(current.axis===axis&&reachedAxisClose(current,proof.requestedAxisEnd,pollMs));
 }
 if(candidate.axis===axis)return reachedAxisClose(candidate,proof.requestedAxisEnd,pollMs);
 const before=proof.requestedAxisFallbackBefore;
 if(before!=null&&candidate.quotedAt!=null&&candidate.quotedAt>=before)return false;
 if(candidate.axis===current.axis){
  const at=candidate.quotedAt??candidate.basisEnd??candidate.basisStart??0;
  const bt=current.quotedAt??current.basisEnd??current.basisStart??0;
  return at>bt;
 }
 return null;
}
export function withQuoteAxisProof(price:DeskLiveQuoteSnapshot,proof?:DeskLiveQuoteSnapshot|null):DeskLiveQuoteSnapshot{
 if(!proof?.requestedAxis||price.requestedAxisEnd!=null||price.requestedAxis!=null&&price.requestedAxis!==proof.requestedAxis)return price;
 const healed=price.axis===proof.requestedAxis&&proof.requestedAxisEnd!=null&&reachedAxisClose(price,proof.requestedAxisEnd,proof.pollIntervalMs??0);
 return {...price,requestedAxis:proof.requestedAxis,requestedAxisOpen:proof.requestedAxisOpen,requestedAxisDate:proof.requestedAxisDate,
  requestedAxisStart:proof.requestedAxisStart,requestedAxisIncomplete:proof.requestedAxisIncomplete&&!healed,requestedAxisEnd:proof.requestedAxisEnd,requestedAxisFallbackBefore:healed?null:proof.requestedAxisFallbackBefore};
}
/** Same axis and trading day, one exact trade vs one 1m bar / daily observation. Returns the
 * winner (true = candidate) or null when the freshness rules below must decide. Same rule as
 * the backend last_known_freshness: a bar wholly at or before the trade cannot beat it, even
 * once the trade's window lapsed; a bar starting after the trade, or a newer daily poll, wins. */
function tradeVersusObservation(candidate:DeskLiveQuoteSnapshot,current:DeskLiveQuoteSnapshot,fresh:boolean):boolean|null{
 if(candidate.axis!==current.axis||candidate.priceDate!==current.priceDate||(candidate.quotedAt!=null)===(current.quotedAt!=null))return null;
 const tradeIsCandidate=candidate.quotedAt!=null,trade=tradeIsCandidate?candidate:current,other=tradeIsCandidate?current:candidate;
 const at=trade.quotedAt as number;
 if(other.basisStart!=null){
  if(other.basisEnd!=null&&other.basisEnd<=at)return tradeIsCandidate;
  if(!fresh)return null;
  return other.basisStart>at?!tradeIsCandidate:tradeIsCandidate;
 }
 if(fresh&&other.source==='daily_observation'&&other.cacheObservedAt!=null){
  return other.cacheObservedAt>at?!tradeIsCandidate:tradeIsCandidate;
 }
 return null;
}
/** Source cadence is an adapter input, never a new freshness setting. */
export function preferQuoteObservation(candidate:DeskLiveQuoteSnapshot,current:DeskLiveQuoteSnapshot,axis:DeskLiveAxis|null,pollMs:number,now:number,continuous=false):boolean|null {
 const proof=current.requestedAxis===axis&&current.requestedAxisStart!=null?current:candidate.requestedAxis===axis?candidate:null;
 if(proof?.requestedAxisStart!=null&&now<proof.requestedAxisStart){
  const premature=(q:DeskLiveQuoteSnapshot)=>q.axis===axis&&q.source.startsWith('daily_')&&q.priceDate>=(proof.requestedAxisDate??'');
  if(premature(candidate))return false;if(premature(current))return true;
 }
 const close=candidate.source==='daily_close'?candidate:current.source==='daily_close'?current:null;
 if(close?.requestedAxis===axis&&close.requestedAxisOpen===false&&close.requestedAxisEnd!=null
   &&!(close.requestedAxisStart!=null&&now>=close.requestedAxisStart&&close.priceDate<(close.requestedAxisDate??''))){
  const other=close===candidate?current:candidate;
  const at=other.quotedAt??other.basisStart;
  if(other.source!=='daily_close'&&other.axis===axis&&other.priceDate===close.priceDate&&at!=null&&at<close.requestedAxisEnd)return close===candidate;
 }
 const closed=closedAxisPreference(candidate,current,axis,pollMs);if(closed!=null)return closed;
 if(!continuous){if((candidate.axis===axis)!==(current.axis===axis))return candidate.axis===axis;return null;}
 const a=quoteObservationFresh(candidate,now,pollMs),b=quoteObservationFresh(current,now,pollMs);
 const traded=tradeVersusObservation(candidate,current,a&&b);if(traded!=null)return traded;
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

/**
 * 표시 전용 보조 관측(애프터 마지막 값)의 배경 갱신 병합.
 *
 * 같은 값·같은 날짜의 daily_close 가 stored_only → 정식 조회 → 30초 폴 →
 * 차트 관측으로 계속 덮여도 관측 줄이 사라지거나 되살아나지 않게 한다.
 * 실시간 체결(kind==="live_tick")에는 보조 관측을 싣지 않는다 — 현재가는
 * 순수 실시간이고, 보조 줄은 정규장 종가를 보여 주는 동안에만 의미가 있다.
 *
 * - 후보에 관측이 없고 현재에 있으면, 같은 거래일·같은 출처의 종가가 유지되는
 *   동안(폴·차트가 관측 필드를 모르는 응답으로 덮은 경우) 현재 관측을 보존한다.
 * - 둘 다 있으면 새 거래일은 즉시 채택하고, 같은 거래일에서는 observed 끼리
 *   더 최신(또는 같은) 시각을 유지해 역행을 막는다. 현재 observed 를 일시적
 *   absent 로 지우지 않되, 서버가 stale(창 밖 근거)이라 판정하면 채택한다.
 */
export function mergeSecondaryObservation(
 current:DeskLiveQuoteSnapshot|null|undefined,
 candidate:DeskLiveQuoteSnapshot,
):DeskSecondaryQuoteObservation|undefined{
 const next=candidate.secondaryObservation;
 if(candidate.kind==='live_tick')return undefined;
 const prev=current?.secondaryObservation;
 if(!next)return prev&&current&&candidate.priceDate===current.priceDate&&candidate.source===current.source?prev:undefined;
 if(!prev)return next;
 // 값이 같으면 새 객체를 만들지 않는다 — 30초 폴마다 동일한 응답이 와도
 // store emit/리렌더가 발생하지 않도록 항상 이전 참조를 그대로 돌려준다.
 if(sameSecondaryObservation(prev,next))return prev;
 if(candidate.priceDate>current!.priceDate)return next;
 if(candidate.priceDate<current!.priceDate)return prev;
 if(prev.status==='observed'){
  if(next.status==='observed'){
   if(next.quotedAt==null)return prev;
   if(prev.quotedAt==null)return next;
   return next.quotedAt>=prev.quotedAt?next:prev;
  }
  return next.status==='stale'?next:prev;
 }
 return next;
}

/** 보조 관측 값 동등성 — 참조가 달라도 필드가 같으면 같은 관측이다. */
export function sameSecondaryObservation(
 a:DeskSecondaryQuoteObservation|null|undefined,
 b:DeskSecondaryQuoteObservation|null|undefined,
):boolean{
 if(a===b)return true;
 if(!a||!b)return false;
 return a.session===b.session&&a.price===b.price&&a.priceDate===b.priceDate&&
  a.quotedAt===b.quotedAt&&a.source===b.source&&a.status===b.status;
}

/** 후보 객체에 병합 결과를 얹는다. 변화가 없으면 원래 참조를 그대로 돌려준다. */
export function withMergedSecondaryObservation<T extends DeskLiveQuoteSnapshot>(
 candidate:T,current:DeskLiveQuoteSnapshot|null|undefined,
):T{
 const merged=mergeSecondaryObservation(current,candidate);
 if(merged===candidate.secondaryObservation)return candidate;
 return {...candidate,secondaryObservation:merged};
}
