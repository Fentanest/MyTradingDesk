/** Market-common controlled minute read. mq is fixed by the desk before any anchor/slot wait. */
import { HistoryBackfillPending } from '@/components/markets/shared/desk/live/history-backfill';
import { apiPost, type ApiRequestOptions } from './client';
import { getMinuteAnchor, type MinuteAnchor } from './web-session';
import { decodeMinuteAcquisition, type MinuteAcquisition } from './chart-observation';
import { waitForDeskRequest } from '@/components/markets/shared/desk/live/request-timeout';
import { withDeskRequestTimeout } from '@/components/markets/shared/desk/live/request-timeout';
export function minuteTimes(a: MinuteAnchor, mq: number) {
  if (a.origin!==performance.timeOrigin || ![mq,a.m0,a.m1,a.server_ms].every(Number.isFinite) || a.m1<a.m0 || performance.now()<Math.max(mq,a.m1)) throw Error('clock_unverified');
  const elapsed_ms=mq-a.m0,rtt_ms=a.m1-a.m0;
  const started_at_ms=Math.floor(a.server_ms+elapsed_ms-rtt_ms);
  return {anchor_id:a.anchor_id,elapsed_ms,rtt_ms,started_at_ms,deadline_ms:started_at_ms+20000};
}
export async function controlledMinuteRead<T>(url: string, options: ApiRequestOptions | undefined, mq: number,
  read: (url: string, options: ApiRequestOptions) => Promise<T>): Promise<T> {
  const request_id=crypto.randomUUID();
  const left=20000-(performance.now()-mq);
  if (!Number.isFinite(left) || left<=0) throw Error('minute expired');
  return withDeskRequestTimeout(options?.signal,async signal=>{
    const anchor=await getMinuteAnchor();
    if (signal.aborted || performance.now()-mq>=20000) throw Error('minute expired');
    const control={request_id,...minuteTimes(anchor,mq)};
    let sent=false,cancelSent=false;
    const cancel=()=>{
      if (sent && !cancelSent) {
        cancelSent=true;performance.mark(`desk-minute-cancel:${request_id}`);
        void apiPost<{state?:string;gate_closed?:boolean;core_ack?:boolean}>('/api/markets/realtime/minute-candles/cancel',control)
          .then(ack=>{if(ack.state==='cancelled' && ack.gate_closed && ack.core_ack)performance.mark(`desk-minute-cancel-ack:${request_id}`);})
          .catch(()=>{/* ACK unconfirmed; the original deadline still bounds work. */});
      }
    };
    signal.addEventListener('abort',cancel,{once:true});
    try {
      const target=new URL(url,'http://minute.local');
      for (const [key,value] of Object.entries(control)) target.searchParams.set(key,String(value));
      if (signal.aborted || performance.now()-mq>=20000) throw Error('minute expired');
      sent=true;
      return await read(target.pathname+target.search,{...options,signal});
    } catch(error) {cancel();throw error;
    } finally {signal.removeEventListener('abort',cancel);}
  },left);
}

/** One logical acquisition owns the control and timeout across the response gap. */
export function createMinuteAcquisition(parent: AbortSignal | undefined, mq: number, generation: number) {
  const controller = new AbortController();
  const request_id = crypto.randomUUID();
  let control: ReturnType<typeof minuteTimes> & {request_id: string};
  let sent = false, closed = false, cancelSent = false;
  let prior: MinuteAcquisition | null = null;
  const clean = () => {
    if (closed) return;
    closed = true; clearTimeout(timer);
    parent?.removeEventListener('abort', cancel);
    controller.signal.removeEventListener('abort', cancel);
  };
  const cancel = () => {
    if (closed) return;
    if (sent && !cancelSent) {
      cancelSent = true;
      void apiPost<{state?:string;gate_closed?:boolean;core_ack?:boolean}>('/api/markets/realtime/minute-candles/cancel', control)
        .then(ack => { if (ack.state === 'cancelled' && ack.gate_closed && ack.core_ack) performance.mark(`desk-minute-cancel-ack:${request_id}`); })
        .catch(() => { /* Unconfirmed cancellation stays unconfirmed; no retry. */ });
    }
    clean(); controller.abort();
  };
  const left = 20000 - (performance.now() - mq);
  const timer = setTimeout(cancel, Math.max(0, left));
  controller.signal.addEventListener('abort', cancel, {once:true});
  parent?.addEventListener('abort', cancel, {once:true});
  if (parent?.aborted || !Number.isFinite(left) || left <= 0) cancel();
  let anchor: Promise<void> | undefined;
  return {
    cancel,
    async read<T>(url: string, options: ApiRequestOptions | undefined,
      read: (url: string, options: ApiRequestOptions | undefined) => Promise<T>): Promise<T> {
      try {
        if (closed) throw Error('조회가 종료되었습니다');
        anchor ??= getMinuteAnchor().then(a => { control = {request_id, ...minuteTimes(a, mq)}; });
        await waitForDeskRequest(anchor, controller.signal);
        if (closed || performance.now() - mq >= 20000) throw Error('조회 만료');
        const target = new URL(url, 'http://minute.local');
        for (const [key,value] of Object.entries(control!)) target.searchParams.set(key, String(value));
        target.searchParams.set('acquisition', 'first_page_v1');
        target.searchParams.set('request_generation', String(generation));
        if (prior?.continuation) target.searchParams.set('continuation', prior.continuation);
        sent = true;
        const response = await waitForDeskRequest(read(target.pathname + target.search, {...options, signal:controller.signal}), controller.signal);
        const next = decodeMinuteAcquisition((response as {chart_acquisition?:unknown}).chart_acquisition);
        if (next && (next.request_generation !== generation || next.deadline_ms > control!.deadline_ms ||
            (prior && (next.acquisition_id !== prior.acquisition_id || next.revision <= prior.revision ||
              next.deadline_ms !== prior.deadline_ms || next.api_authority_before !== prior.api_authority_before)))) throw Error('분봉 응답 확인 실패');
        if (!next && prior) throw Error('분봉 응답 확인 실패');
        prior = next;
        // Bars received before the failure stay usable; only an empty failure is an error.
        const candles = (response as {candles?: unknown}).candles;
        if ((next?.state === 'failed' || next?.state === 'expired') && !(Array.isArray(candles) && candles.length)) throw Error('조회 실패');
        if (next?.state !== 'partial') clean();
        return response;
      } catch (error) { cancel(); throw error; }
    },
  };
}
export type MinuteRead = ReturnType<typeof createMinuteAcquisition>;

/** One pending classification for every market, before any adapter/cache sees rows. */
export async function readMinuteHistory<T extends { empty_kind?: string | null; backfill_bars?: number }>(
  url: string, options: ApiRequestOptions | undefined, mq: number | undefined,
  read: (url: string, options: ApiRequestOptions | undefined) => Promise<T>,
  acquisition?: MinuteRead,
): Promise<T> {
  const response = acquisition ? await acquisition.read(url, options, read) : mq == null ? await read(url, options) : await controlledMinuteRead(url, options, mq, read);
  if (response.empty_kind === "history_backfill") throw new HistoryBackfillPending(response.backfill_bars);
  return response;
}
