import { getDailyLiveCandles, type SessionQuoteMarket } from "@/lib/api/market";
import { registerWebSessionCache, webSessionGeneration } from "@/lib/api/web-session";
import { waitForDeskRequest, withDeskRequestTimeout } from "./request-timeout";
import { krAfterAnswerMatches, krAnswerOtherStock, krNotePollFailure, nextKrDisplaySeq } from "./kr-daily-display";

type Read = {
  /** displaySeq: send number of this request (after-hours display order). */
  promise: Promise<Awaited<ReturnType<typeof getDailyLiveCandles>> & { displaySeq: number }>;
  controller: AbortController;
  waiters: number;
};
const pending = new Map<string, Read>();
/** Per stock: bar times the last valid krx D answer carried after-hours displays for. */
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
        if (!after) return { ...response, displaySeq };
        // AC6: another stock's answer is a failed answer, never shown; an answer that does not prove
        // stock, axis and period keeps its regular rows without any after-hours display.
        if (krAnswerOtherStock(response, code)) throw new Error("일봉 응답 확인 실패");
        if (!krAfterAnswerMatches(response, code)) return { ...response, after_display_protocol: undefined, boot_id: undefined,
          candles: (response.candles ?? []).map(({ daily_display: _unproven, ...bar }) => bar), displaySeq };
        // A failure answer (the hop got no answer: no displays attached) is a failed send too; the
        // live path still shows its error as before.
        if (response.error) krNotePollFailure({ code, seq: displaySeq, times: afterTimes.get(code) ?? [] });
        else afterTimes.set(code, (response.candles ?? []).filter(bar => bar.daily_display).map(bar => bar.ts));
        return { ...response, displaySeq };
      }).catch(error => {
        // C: this send failed for every date the poll answers; its consumers leaving is no failure.
        if (after && !controller.signal.aborted) krNotePollFailure({ code, seq: displaySeq, times: afterTimes.get(code) ?? [] });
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
