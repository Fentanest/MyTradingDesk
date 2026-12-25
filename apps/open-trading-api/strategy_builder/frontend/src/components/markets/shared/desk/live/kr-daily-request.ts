import { getDailyLiveCandles, type SessionQuoteMarket } from "@/lib/api/market";
import { KR_SESSION_TO_VENUE } from "@/lib/api/session-authority";
import { registerWebSessionCache, webSessionGeneration } from "@/lib/api/web-session";
import { waitForDeskRequest, withDeskRequestTimeout } from "./request-timeout";
import { krAnswerIdentity, krNotePollFailure, krResponseBoot, nextKrDisplaySeq } from "./kr-daily-display";

type Read = {
  /** displaySeq: send number of this request (after-hours display order). */
  promise: Promise<Awaited<ReturnType<typeof getDailyLiveCandles>> & { displaySeq: number }>;
  controller: AbortController;
  waiters: number;
};
const pending = new Map<string, Read>();
/** Per stock: bar times the last proven krx D answer carried after-hours displays for. */
const afterTimes = new Map<string, number[]>();
registerWebSessionCache(() => {
  for (const read of pending.values()) read.controller.abort();
  pending.clear();
});

// Chart and technical panels read the same daily series on entry. Share only
// the running request: settled/failed results never suppress a fresh read.
export async function sharedKrDailyRequest(
  code: string,
  market: SessionQuoteMarket,
  period: "D" | "W" | "M" | "Y",
  signal?: AbortSignal,
) {
  if (signal?.aborted) throw new DOMException("요청이 취소되었습니다", "AbortError");
  const key = JSON.stringify([webSessionGeneration(), code, market, period]);
  let read = pending.get(key);
  if (!read) {
    const controller = new AbortController();
    const displaySeq = nextKrDisplaySeq();
    const after = market === "J" && period === "D"; // the answer carries after-hours displays
    read = {
      controller,
      waiters: 0,
      promise: withDeskRequestTimeout(controller.signal, requestSignal =>
        getDailyLiveCandles(code, market, period, undefined, { signal: requestSignal })).then(response => {
        // AC6: an answer naming another stock, axis or period is not this request's answer: none of
        // its rows is shown (a KRX daily chart never draws an NXT or weekly close).
        const identity = krAnswerIdentity(response, code, KR_SESSION_TO_VENUE[market], period);
        if (identity === "other") throw new Error("일봉 응답 확인 실패");
        if (!after) return { ...response, displaySeq };
        // No stock_code (an older gateway): the official rows stand, no after-hours display.
        if (identity === "unproven") return { ...response, after_display_protocol: undefined, boot_id: undefined,
          candles: (response.candles ?? []).map(({ daily_display: _unproven, ...bar }) => bar), displaySeq };
        // A failure answer (HTTP 200 with error: no displays attached) is a failure of its boot; it
        // counts only while that boot is the confirmed one. The live path shows its error as before.
        if (response.error) {
          const boot = krResponseBoot(response);
          if (boot) krNotePollFailure({ code, seq: displaySeq, times: afterTimes.get(code) ?? [], boot });
        } else afterTimes.set(code, (response.candles ?? []).filter(bar => bar.daily_display).map(bar => bar.ts));
        return { ...response, displaySeq };
      }).catch(error => {
        // C: the request itself failed for every date the poll answers; its consumers leaving is no failure.
        if (after && !controller.signal.aborted) krNotePollFailure({ code, seq: displaySeq, times: afterTimes.get(code) ?? [], boot: null });
        throw error;
      }),
    };
    pending.set(key, read);
    const current = read;
    const remove = () => { if (pending.get(key) === current) pending.delete(key); };
    read.promise.then(remove, remove);
  }
  read.waiters++;
  try {
    return await waitForDeskRequest(read.promise, signal);
  } finally {
    // One consumer's cleanup must not cancel the other's response. If all
    // leave, evict synchronously so a remount cannot inherit an aborted read.
    if (--read.waiters === 0 && pending.get(key) === read) {
      pending.delete(key);
      read.controller.abort();
    }
  }
}
