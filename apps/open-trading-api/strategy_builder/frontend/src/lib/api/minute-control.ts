/** Market-common controlled minute read. mq is fixed by the desk before any anchor/slot wait. */
import { HistoryBackfillPending } from '@/components/markets/shared/desk/live/history-backfill';
import { apiPost, type ApiRequestOptions } from './client';
import { getMinuteAnchor, type MinuteAnchor } from './web-session';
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

/** One pending classification for every market, before any adapter/cache sees rows. */
export async function readMinuteHistory<T extends { empty_kind?: string | null; backfill_bars?: number }>(
  url: string, options: ApiRequestOptions | undefined, mq: number | undefined,
  read: (url: string, options: ApiRequestOptions | undefined) => Promise<T>,
): Promise<T> {
  const response = mq == null ? await read(url, options) : await controlledMinuteRead(url, options, mq, read);
  if (response.empty_kind === "history_backfill") throw new HistoryBackfillPending(response.backfill_bars);
  return response;
}
