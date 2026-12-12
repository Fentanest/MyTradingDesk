/** Market-common controlled minute read. mq is fixed by the desk; the request id names the read and the server owns the 20 s limit. */
import { HistoryBackfillPending } from '@/components/markets/shared/desk/live/history-backfill';
import { apiPost, type ApiRequestOptions } from './client';
import { decodeMinuteAcquisition, type MinuteAcquisition } from './chart-observation';
import { DESK_HTTP_TIMEOUT_MS, waitForDeskRequest, withDeskRequestTimeout } from '@/components/markets/shared/desk/live/request-timeout';
import { randomUUID } from '@/lib/random-uuid';
export async function controlledMinuteRead<T>(url: string, options: ApiRequestOptions | undefined, mq: number,
  read: (url: string, options: ApiRequestOptions) => Promise<T>): Promise<T> {
  const request_id=randomUUID();
  const left=20000-(performance.now()-mq);
  if (!Number.isFinite(left) || left<=0) throw Error('minute expired');
  return withDeskRequestTimeout(options?.signal,async signal=>{
    if (signal.aborted || performance.now()-mq>=20000) throw Error('minute expired');
    const control={request_id};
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

const PAGE_IDLE_MS = 20_000;

/** Keep the logical control between pages while bounding each read and idle gap. */
export function createMinuteAcquisition(parent: AbortSignal | undefined, mq: number, generation: number) {
  const controller = new AbortController();
  const request_id = randomUUID();
  const control = {request_id};
  let sent = false, closed = false, reading = false;
  let prior: MinuteAcquisition | null = null;
  const seenTokens = new Set<string>();
  let timer: ReturnType<typeof setTimeout> | undefined;
  let idleUntil = 0;
  const firstPageLeft = (now: number) => DESK_HTTP_TIMEOUT_MS - (now - mq);
  const clean = () => {
    if (closed) return;
    closed = true;
    clearTimeout(timer);
    parent?.removeEventListener('abort', cancel);
  };
  const cancel = () => {
    if (closed) return;
    clean();
    if (sent) {
      void apiPost<{state?:string;gate_closed?:boolean;core_ack?:boolean}>('/api/markets/realtime/minute-candles/cancel', control)
        .then(ack => { if (ack.state === 'cancelled' && ack.gate_closed && ack.core_ack) performance.mark(`desk-minute-cancel-ack:${request_id}`); })
        .catch(() => { /* Unconfirmed cancellation stays unconfirmed; no retry. */ });
    }
    controller.abort();
  };
  parent?.addEventListener('abort', cancel, {once:true});
  const initialLeft = firstPageLeft(performance.now());
  if (parent?.aborted || !Number.isFinite(initialLeft) || initialLeft <= 0) cancel();
  else timer = setTimeout(cancel, initialLeft);
  return {
    cancel,
    async read<T>(url: string, options: ApiRequestOptions | undefined,
      read: (url: string, options: ApiRequestOptions | undefined) => Promise<T>): Promise<T> {
      if (closed) throw Error('조회가 종료되었습니다');
      if (reading) throw Error('분봉 조회가 진행 중입니다');
      reading = true;
      try {
        const started = performance.now();
        const left = prior ? DESK_HTTP_TIMEOUT_MS : firstPageLeft(started);
        if (!Number.isFinite(left) || left <= 0 || (prior && started >= idleUntil)) throw Error('조회 만료');
        clearTimeout(timer);
        timer = setTimeout(cancel, left);
        const target = new URL(url, 'http://minute.local');
        for (const [key,value] of Object.entries(control)) target.searchParams.set(key, String(value));
        target.searchParams.set('acquisition', 'first_page_v1');
        target.searchParams.set('request_generation', String(generation));
        if (prior?.continuation) target.searchParams.set('continuation', prior.continuation);
        sent = true;
        const response = await waitForDeskRequest(read(target.pathname + target.search, {...options, signal:controller.signal}), controller.signal);
        if (closed || performance.now() - started >= left) throw Error('조회 만료');
        const next = decodeMinuteAcquisition((response as {chart_acquisition?:unknown}).chart_acquisition);
        if (next && (next.request_generation !== generation ||
            (prior && (next.acquisition_id !== prior.acquisition_id || next.revision <= prior.revision ||
              next.deadline_ms < prior.deadline_ms || next.api_authority_before !== prior.api_authority_before)))) throw Error('분봉 응답 확인 실패');
        if (!next && prior) throw Error('분봉 응답 확인 실패');
        if (next?.state === 'partial') {
          const token = next.continuation;
          if (token == null || token.length !== 64 || /\s/.test(token) || seenTokens.has(token)) throw Error('분봉 응답 확인 실패');
          seenTokens.add(token);
        }
        prior = next;
        // Bars received before the failure stay usable; only an empty failure is an error.
        const candles = (response as {candles?: unknown}).candles;
        if ((next?.state === 'failed' || next?.state === 'expired') && !(Array.isArray(candles) && candles.length)) throw Error('조회 실패');
        if (next?.state !== 'partial') clean();
        return response;
      } catch (error) {
        cancel();
        throw error;
      } finally {
        reading = false;
        if (!closed) {
          clearTimeout(timer);
          idleUntil = performance.now() + PAGE_IDLE_MS;
          timer = setTimeout(cancel, PAGE_IDLE_MS);
        }
      }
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
