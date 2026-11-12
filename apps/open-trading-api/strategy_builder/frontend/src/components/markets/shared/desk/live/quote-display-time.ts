import type {DeskInstrument,MarketId} from '../types';
import type {DeskLiveAxis,DeskLiveQuoteSnapshot} from './types';
import {toKrQuoteFrame} from './kr';
import {toUsQuoteFrame} from './us';
import {quoteSourceLabel,quoteSnapshotAfter} from './useQuoteOnlyStream';
import {preferQuoteObservation,quoteFallbackAllowed,withQuoteReference,withQuoteAxisProof} from './quote-observation';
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
export function chooseDisplayedQuote(live:DeskLiveQuoteSnapshot|null|undefined,item:DeskInstrument|undefined,market:MarketId,axis:DeskLiveAxis|null,pollMs:number,chart?:DeskLiveQuoteSnapshot|null,now=Date.now()):DeskLiveQuoteSnapshot|null {
 let chosen=live??null;
 for(const candidate of [polledQuoteObservation(item,market),chart]){
  if(!candidate)continue;
  if(!chosen){chosen=candidate;continue}
  const preferred=preferQuoteObservation(candidate,chosen,axis,pollMs,now,quoteFallbackAllowed(axis,live,now));
  if(preferred??quoteSnapshotAfter(candidate,chosen,'open'))chosen=candidate;
 }
 if(chosen)chosen=withQuoteAxisProof(withQuoteReference(chosen,live),live);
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
