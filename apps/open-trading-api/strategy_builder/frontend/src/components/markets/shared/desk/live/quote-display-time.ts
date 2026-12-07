import type {DeskInstrument,MarketId} from '../types';
import type {DeskLiveAxis,DeskLiveQuoteSnapshot,DeskSecondaryQuoteObservation} from './types';
import type {SessionAuthority} from '@/lib/api/session-authority';
import {toKrQuoteFrame} from './kr';
import {toUsQuoteFrame} from './us';
import {QUOTE_LOOKUP_FAILED_STORED,quoteSourceLabel,quoteSnapshotAfter} from './useQuoteOnlyStream';
import {preferQuoteObservation,quoteFallbackAllowed,withMergedSecondaryObservation,withQuoteReference,withQuoteAxisProof} from './quote-observation';
import {marketRulesFor} from './market-rules';
import type {DeskLiveOverlay} from './types';

/** Labels follow the same owner as the displayed price. No event/snapshot is
 * published here and neither validation time nor recv_ts is a trade clock. */
export function displayedQuoteSourceLabel(
 live:DeskLiveQuoteSnapshot|null|undefined,
 polled:Pick<DeskInstrument,'code'|'price'|'quoteFrame'>|undefined,
 market:MarketId,axis?:DeskLiveAxis|null,
):string|null{
 if(live)return quoteSourceLabel(live,market,axis);
 if(polled?.price==null||!Number.isFinite(polled.price)||polled.price<=0)return null;
 const raw=polled.quoteFrame;
 const frame=raw?(market==='kr'?toKrQuoteFrame:toUsQuoteFrame)({...raw,code:polled.code,price:polled.price}):null;
 const supplied=String(raw?.date??'').replace(/^(\d{4})(\d{2})(\d{2})$/,'$1-$2-$3');
 const validDate=/^\d{4}-\d{2}-\d{2}$/.test(supplied)&&Number.isFinite(Date.parse(supplied+'T00:00:00Z'))&&new Date(supplied+'T00:00:00Z').toISOString().slice(0,10)===supplied;
 const date=frame?.tradingDate??(validDate?supplied:'');
 return quoteSourceLabel({axis:frame?.axis??null,source:'polled_quote',priceDate:date,quotedAt:frame?.tradeTs!=null?frame.tradeTs*1000:null},market,axis);
}


/** Presentation only: never publish these observations into an event owner. */
export function polledQuoteObservation(item:DeskInstrument|undefined,market:MarketId):DeskLiveQuoteSnapshot|null {
 if(!item?.quoteFrame||item.price==null||item.price<=0)return null;
 const frame=(market==='kr'?toKrQuoteFrame:toUsQuoteFrame)({...item.quoteFrame,code:item.code,price:item.price});
 if(!frame)return null;
 const date=frame.tradingDate??String(item.quoteFrame.date??'').replace(/^(\d{4})(\d{2})(\d{2})$/,'$1-$2-$3');
 return {kind:'snapshot',code:item.code,price:item.price,change:Number.isFinite(item.quoteFrame.change)?frame.change:null,changeRate:Number.isFinite(item.quoteFrame.change_pct)?frame.changeRate:null,open:frame.open,high:frame.high,low:frame.low,volume:frame.accVolume,strength:frame.strength,tradeTime:frame.tradeTime,ts:0,axis:frame.axis,tradingDate:date,source:'polled_quote',priceDate:date,quotedAt:frame.tradeTs!=null?frame.tradeTs*1000:null,observedAt:null,staleReason:'',durableAt:null,previousClose:Number.isFinite(item.quoteFrame.change)&&Number.isFinite(item.quoteFrame.change_pct)&&item.price-frame.change>0?item.price-frame.change:null};
}
export function chooseDisplayedQuote(live:DeskLiveQuoteSnapshot|null|undefined,item:DeskInstrument|undefined,market:MarketId,axis:DeskLiveAxis|null,pollMs:number,chart?:DeskLiveQuoteSnapshot|null,now=Date.now(),authority?:Readonly<SessionAuthority>|null):DeskLiveQuoteSnapshot|null {
 let chosen=live??null;
 // Server fact first: US closed only when the authority says closed. KR has no
 // state on this branch, so its existing "open" behaviour is preserved.
 const state:"open"|"closed"=market==="us"&&authority?.state==="closed"?"closed":"open";
 for(const candidate of [polledQuoteObservation(item,market),chart]){
  if(!candidate)continue;
  if(!chosen){chosen=candidate;continue}
  const preferred=preferQuoteObservation(candidate,chosen,axis,pollMs,now,quoteFallbackAllowed(axis,live,now,authority));
  if(preferred??quoteSnapshotAfter(candidate,chosen,state))chosen=candidate;
 }
 if(chosen)chosen=withQuoteAxisProof(withQuoteReference(chosen,live),live);
 // 배경 폴·차트 관측이 종가를 덮어도 같은 종가가 유지되는 동안 보조 관측 줄을
 // 잃지 않는다(실시간 체결이면 병합 규칙이 스스로 비운다).
 if(chosen)chosen=withMergedSecondaryObservation(chosen,live??null);
 return chosen&&live?.requestedAxis===axis?{...chosen,requestedAxis:axis,requestedAxisOpen:live.requestedAxisOpen,requestedAxisDate:live.requestedAxisDate}:chosen;
}
export function chartQuoteObservation(overlay:DeskLiveOverlay,timeframe:string,code:string,axis:DeskLiveAxis|null,reference?:DeskLiveQuoteSnapshot|null,market:MarketId='kr'):DeskLiveQuoteSnapshot|null {
 if(timeframe!=='D'&&!/^\d+m$/.test(timeframe))return null;
 const rows=overlay.officialCandles??overlay.candles;
 const bar=rows?.findLast(b=>!b.estimate&&b.volume>0&&Number.isFinite(b.close)&&b.close>0);
 const authority=overlay.candleAuthority;
 if(!bar||!axis||!authority)return null;
 const sourceAxis=bar.marketSession??overlay.candleAxis;
 if(sourceAxis!==axis)return null;
 const parts=new Intl.DateTimeFormat('en-CA',{timeZone:marketRulesFor(market).timeZone,year:'numeric',month:'2-digit',day:'2-digit'}).formatToParts(new Date(bar.time*1000));
 const part=(name:string)=>parts.find(p=>p.type===name)?.value??'';
 const date=(bar.tradingDate??(timeframe==='D'?new Date(bar.time*1000).toISOString().slice(0,10):`${part('year')}-${part('month')}-${part('day')}`)).replace(/^(\d{4})(\d{2})(\d{2})$/,'$1-$2-$3');
 if(!date)return null;
 const transportFailed=authority.liveLegOutcome==='error'||['query_failed','fetch_failed','timeout','provider_not_provided'].includes(authority.providerErrorClass);
 const observed=transportFailed?NaN:Date.parse(authority.stateAsOf);
 const current=bar.unsettled||authority.currentBarTs===bar.time;
 const daily=timeframe==='D';
 const referenceDay=reference?.referenceTradingDate??reference?.priceDate;
 const previous=referenceDay===date?reference?.previousClose:null;
 const change=previous&&previous>0?bar.close-previous:null;
 return {kind:'snapshot',code,axis,requestedAxis:reference?.requestedAxis,requestedAxisOpen:reference?.requestedAxisOpen,requestedAxisDate:reference?.requestedAxisDate,referenceTradingDate:referenceDay===date?reference?.referenceTradingDate:undefined,previousCloseDate:referenceDay===date?reference?.previousCloseDate:undefined,price:bar.close,change,changeRate:change!=null&&previous?change/previous*100:null,strength:null,tradeTime:'',ts:0,tradingDate:date,priceDate:date,source:daily?(current?'daily_observation':'daily_close'):'minute_observation',quotedAt:null,observedAt:null,durableAt:null,staleReason:'chart_observation',previousClose:previous,
  ...(Number.isFinite(observed)&&(current||!daily)?{cacheObservedAt:observed}:{}),
  ...(!daily?{basisMinutes:Number(timeframe.slice(0,-1)),basisStart:bar.time*1000,basisEnd:bar.time*1000+Number(timeframe.slice(0,-1))*60000,basisSession:bar.marketSession??undefined}:{}),open:bar.open,high:bar.high,low:bar.low,volume:bar.volume};
}

/** 저장값을 보여 주는 동안 정식 시세 조회가 실패했으면 그 사실을 같은 출처 문구 뒤에 병기한다.
 * 값(라벨)은 지우지 않는다. 라벨이 없으면(표시할 값이 없으면) 문구는 시세 상태 사유로 간다. */
export function quoteLabelWithLookupError(label:string|null,lookupError:string|null|undefined):string|null{
 return label&&lookupError?`${label} · ${lookupError}`:label;
}

/**
 * 선택 종목의 정식 조회 실패 안내 — **고정 문구**다. 표시 값의 종류(체결·차트 관측·저장값)에 따라
 * 바꾸지 않는다: 그 종류와 시각은 출처 줄이 이미 따로 보여 주고, 표시 값 선택이 배경 갱신마다
 * 바뀌어도 안내 문구가 따라 흔들리면 안 된다(총괄 계약 2026-11-13).
 * 표시할 값이 있으면 「시세 조회 실패」, 전혀 없으면 지연 계열, 실패가 없으면 null.
 */
export function quoteLookupNotice(lookupError:string|null|undefined,displayed:Pick<DeskLiveQuoteSnapshot,'price'>|null|undefined):string|null{
 if(!lookupError)return null;
 if(displayed&&Number.isFinite(displayed.price)&&displayed.price>0)return '시세 조회 실패';
 return lookupError===QUOTE_LOOKUP_FAILED_STORED?'시세 조회 지연':lookupError;
}

const SECONDARY_SESSION_LABELS:Partial<Record<DeskLiveAxis,string>>={
 after:"애프터 마지막",premarket:"프리마켓 마지막",daytime:"주간 마지막",regular:"정규장 마지막",
};
const SECONDARY_ZONE_LABELS:Record<string,string>={ "America/New_York":"ET", "Asia/Seoul":"KST" };

/**
 * 공용 보조 관측 문구. 값이 없거나 낡았으면 값을 지어내지 않고 `-` 로 끝난다.
 * 시장 분기는 라벨 맵·타임존 두 표뿐이고, 국장·미장 모두 이 한 함수를 쓴다.
 * 예) `애프터 마지막 243.12 · 12-04 19:59:58 ET`
 */
export function formatSecondaryQuoteLabel(
 obs:DeskSecondaryQuoteObservation|null|undefined,
 market:MarketId,
 formatPrice:(v:number)=>string,
):string|null{
 if(!obs)return null;
 const label=SECONDARY_SESSION_LABELS[obs.session];
 if(!label)return null;
 if(obs.status!=="observed"||obs.price==null||!Number.isFinite(obs.price)||obs.price<=0||obs.quotedAt==null){
  return `${label} · -`;
 }
 const zone=marketRulesFor(market).timeZone;
 const parts=new Intl.DateTimeFormat("en-US",{timeZone:zone,month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"}).formatToParts(new Date(obs.quotedAt));
 const part=(name:string)=>parts.find(p=>p.type===name)?.value??"";
 const stamp=`${part("month")}-${part("day")} ${part("hour")}:${part("minute")}:${part("second")}`;
 return `${label} ${formatPrice(obs.price)} · ${stamp} ${SECONDARY_ZONE_LABELS[zone]??zone}`;
}
