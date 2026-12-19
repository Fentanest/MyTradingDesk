/** U11 fixed server day, explicit resets, and elapsed-time midnight fence.
 * History is independent. Neither browser wall time nor a prior live curve is
 * a substitute for a newly failed/empty today response. A later response must
 * not postpone the earliest server midnight learned across request intervals. */
import { todayActualStart, type TodayMinuteResponse } from "../../../../../lib/api/today-minute";
import type { DeskCandle, DeskIntraday, DeskIntradayPoint } from "../types";
import type { DeskDomainPatch } from "./types";

/** Wire/calendar adapters supply labels and intervals; both markets use the
 * same point/gap assembly. Unconfirmed observations never bridge a line. */
export function projectTodayPoints(rows: {
  bar: DeskCandle; label: string; plotTs: number; tsEnd?: number;
  continuityEnd?: number; gapBefore?: boolean;
  metadata?: Pick<DeskIntradayPoint, "tradingDate" | "stale" | "sourceAcquiredAt" | "marketSession" | "attribution" | "attributionReason">;
}[]): DeskIntradayPoint[] {
  return rows.map((row, index) => {
    const previous = rows[index - 1];
    return {...row.metadata, t: row.label, value: row.bar.close, volume: row.bar.volume,
      open: row.bar.open, high: row.bar.high, low: row.bar.low,
      ts: row.bar.time, plotTs: row.plotTs, tsEnd: row.tsEnd,
      gapBefore: !!row.gapBefore || row.metadata?.attribution === "unconfirmed" || previous?.metadata?.attribution === "unconfirmed"
        || (previous?.continuityEnd != null && previous.continuityEnd < row.bar.time),
    };
  });
}

export function resetTodayIntraday(previous?: Partial<DeskIntraday>): Partial<DeskIntraday> {
  return {...previous, points: [], vwap: null, prevClose: null, today: null};
}
/** Common today result after wire/calendar decoding. Empty success resets all
 * live values; recorded history is merged separately by the existing consumer. */
export function buildTodaySeriesPatch(input: {
  points: DeskIntradayPoint[];
  today?: DeskIntraday["today"];
  prevClose?: number | null;
  vwapDigits?: number;
  aftermarketSupport?: DeskDomainPatch["overlay"]["aftermarketSupport"];
  partialNote?: string;
}): DeskDomainPatch {
  let volume = 0, weighted = 0;
  for (const point of input.points) {
    if (point.volume == null) continue;
    volume += point.volume;
    weighted += point.value * point.volume;
  }
  const vwap = volume > 0 ? weighted / volume : null;
  const scale = input.vwapDigits == null ? null : 10 ** input.vwapDigits;
  return { overlay: {
    ...(input.aftermarketSupport === undefined ? {} : { aftermarketSupport: input.aftermarketSupport }),
    intraday: { points: input.points, vwap: vwap == null || scale == null ? vwap : Math.round(vwap * scale) / scale,
      prevClose: input.prevClose ?? null, today: input.today ?? null },
  }, partialNote: input.partialNote };
}
export function todayIntradayPatch(response: TodayMinuteResponse): DeskDomainPatch {
  const points: DeskIntradayPoint[]=response.candles.map((c,i)=>{
    const slot=response.expected_slots.find((s)=>s.ts===c.ts)!;
    const previous=i>0?response.expected_slots.find((s)=>s.ts===response.candles[i-1].ts):undefined;
    const plotTs=todayActualStart(slot,response.execution_windows);
    return {t:new Date(c.ts*1000+9*3600000).toISOString().slice(11,16),value:c.c,volume:c.v,open:c.o,high:c.h,low:c.l,
      ts:c.ts,plotTs,tsEnd:slot.ts_end,gapBefore:!!previous&&previous.ts_end<plotTs,
      stale:c.stale===true,sourceAcquiredAt:c.source_acquired_at??null};
  });
  const notes:string[]=[];
  const reason = {available:"",before_open:"선택 거래 창 시작 전",closed_day:"확인된 휴장일",calendar_unavailable:"거래일·거래 창 확인 불가",no_data:"체결 데이터 미수신",partial:"일부 체결 데이터 확인 불가",fetch_failed:"당일 체결 데이터 조회 실패"}[response.window_status];
  if(reason) notes.push(reason);
  if(response.coverage_status==="partial") notes.push(`부분 기준 · 필수 ${response.coverage.required_count} / 확인 ${response.coverage.observed_count}`);
  if(response.feed_overlay_reason)notes.push("실시간 봉 수신 세대 확인 불가");
  const stalePoints=points.filter((point)=>point.stale);
  if(stalePoints.length) notes.push(`오래된 분봉 ${stalePoints.length}개 · 새 분봉과 구분 표시`);
  return buildTodaySeriesPatch({points,
    today:{startTs:response.window.start_ts,endTs:response.window.end_ts,asOf:response.as_of,
      tradingDate:response.trading_date,coverage:response.coverage_status,status:response.window_status},
    partialNote:notes.join(" · ")});
}
export class TodayResponseFence {
  private acceptedAsOf=-Infinity;
  private acceptedDate="";
  private minimumAsOfDate="";
  private boundaryAt=Infinity;
  private boundaryDate="";
  accept(asOf:string,date:string,monotonicMs:number,requestedAt=monotonicMs):boolean {
    this.expire(monotonicMs);
    const stamp=Date.parse(asOf);
    if(!Number.isFinite(stamp)||!/^\d{4}-\d{2}-\d{2}$/.test(date)||!Number.isFinite(requestedAt)||requestedAt>monotonicMs)return false;
    // Server as_of and trading_date are separate axes: on a holiday or before
    // the open the previous trading day is served with today's as_of.
    const asOfDate=new Date(stamp+9*3600000).toISOString().slice(0,10);
    if(stamp<this.acceptedAsOf||date<this.acceptedDate||asOfDate<this.minimumAsOfDate)return false;
    const fenceDay=asOfDate>date?asOfDate:date;
    if(this.boundaryDate!==""&&asOfDate>=this.boundaryDate) {
      this.minimumAsOfDate=asOfDate;
      this.boundaryAt=Infinity; // A server-confirmed next day replaces the old fence.
    }
    const nextMidnight=Date.parse(`${fenceDay}T00:00:00+09:00`)+86400000;
    // The server fixed as_of somewhere inside this request interval. Using
    // its beginning is conservative under latency and catches first-load
    // requests spanning midnight, without trusting the browser wall clock.
    this.boundaryAt=Math.min(this.boundaryAt,requestedAt+Math.max(0,nextMidnight-stamp));
    this.boundaryDate=new Date(nextMidnight+9*3600000).toISOString().slice(0,10);
    if(this.expire(monotonicMs))return false;
    this.acceptedAsOf=stamp;
    if(date>this.acceptedDate)this.acceptedDate=date;
    return true;
  }
  expire(monotonicMs:number):boolean {
    if(monotonicMs<this.boundaryAt)return false;
    this.minimumAsOfDate=this.boundaryDate;
    this.boundaryAt=Infinity;
    return true;
  }
  delay(monotonicMs:number):number {return this.boundaryAt-monotonicMs;}
}

export function todayPlot(points: DeskIntradayPoint[],window: DeskIntraday["today"],y:(value:number)=>number) {
  const valid=window?.startTs!=null&&window.endTs!=null&&window.endTs>window.startTs;
  const x=(i:number)=>valid?((points[i].plotTs??points[i].ts??window.startTs!)-window.startTs!)/(window.endTs!-window.startTs!)*100:i/Math.max(1,points.length-1)*100;
  const groups:number[][]=[];
  points.forEach((p,i)=>{if(i===0||p.gapBefore)groups.push([]);groups[groups.length-1].push(i);});
  return {x, paths:groups.map((g)=>g.map((i,j)=>`${j===0?"M":"L"}${x(i).toFixed(2)},${y(points[i].value).toFixed(2)}`).join(" ")),
    areas:groups.map((g)=>`${g.map((i,j)=>`${j===0?"M":"L"}${x(i).toFixed(2)},${y(points[i].value).toFixed(2)}`).join(" ")} L${x(g[g.length-1]).toFixed(2)},100 L${x(g[0]).toFixed(2)},100 Z`),
    singles:groups.filter((g)=>g.length===1).map((g)=>g[0])};
}

/** Historical 3m provider rows are display-only and retain their actual day. */
export function lastRecordedIntradayPatch(initial: DeskDomainPatch, rows: DeskCandle[], zone: string): DeskDomainPatch {
 const received = initial.overlay.intraday;
 if (received?.points?.length) {
  const points = received.points;
  const actualDate = (point: DeskIntradayPoint) => point.tradingDate || (point.ts ? new Intl.DateTimeFormat("en-CA", {timeZone:zone,year:"numeric",month:"2-digit",day:"2-digit"}).format(new Date(point.ts*1000)) : "");
  const date = actualDate(points[points.length-1]);
  if (!date || received.today?.tradingDate === date) return initial;
  const last = points.filter(point=>actualDate(point)===date);
  if (!last[0].ts || !last[last.length-1].ts) return initial;
  const patch=buildTodaySeriesPatch({points:last,today:{startTs:last[0].ts!,endTs:last[last.length-1].tsEnd??last[last.length-1].ts!+180,asOf:new Date(last[last.length-1].ts!*1000).toISOString(),tradingDate:date,coverage:"partial",status:"last_recorded"}});
  return {...initial,...patch,overlay:{...initial.overlay,...patch.overlay}};
 }
 if (!rows.length) return initial;
 const dateOf = (bar: DeskCandle) => bar.tradingDate || new Intl.DateTimeFormat("en-CA", {timeZone:zone,year:"numeric",month:"2-digit",day:"2-digit"}).format(new Date(bar.time*1000));
 const lastDate = dateOf(rows[rows.length-1]);
 const last = rows.filter(bar => dateOf(bar) === lastDate);
 const clock = new Intl.DateTimeFormat("en-GB", {timeZone:zone,hour:"2-digit",minute:"2-digit",hourCycle:"h23"});
 const patch = buildTodaySeriesPatch({points:projectTodayPoints(last.map(bar=>({bar,label:clock.format(new Date(bar.time*1000)),plotTs:bar.time,tsEnd:bar.time+180,continuityEnd:bar.time+180}))),
  today:{startTs:last[0].time,endTs:last[last.length-1].time+180,asOf:new Date(last[last.length-1].time*1000).toISOString(),tradingDate:lastDate,coverage:"partial",status:"last_recorded"},
  partialNote:`마지막 기록 · ${lastDate}`});
 return {...initial,...patch,overlay:{...initial.overlay,...patch.overlay}};
}

/** Same-date change belongs to the displayed observation, never today's date. */
export function intradayQuoteBasis(data: Partial<DeskIntraday> | undefined, quote: import("./types").DeskLiveQuoteSnapshot | null) {
 if (!data || data.prevClose != null || !quote || quote.change == null || quote.priceDate !== data.today?.tradingDate) return data;
 const previous = quote.price - quote.change;
 return previous > 0 ? {...data,prevClose:previous} : data;
}

/** Midnight or a failed refresh cannot erase an already received display curve. */
export function retainLastIntraday(previous: Partial<DeskIntraday> | undefined, zone: string): Partial<DeskIntraday> {
 if (!previous?.points?.length) return resetTodayIntraday(previous);
 const retained=lastRecordedIntradayPatch({overlay:{intraday:{...previous,today:null}}},[],zone).overlay.intraday!;
 return {...previous,...retained,prevClose:previous.today?.tradingDate===retained.today?.tradingDate?previous.prevClose??null:null};
}
