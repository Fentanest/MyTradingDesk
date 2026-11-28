import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { sharedKrDailyRequest } from "./kr-daily-request";
import { KR_RANGE_FAILED, NO_KR_AFTER_KEPT, keepKrDailyDisplay, krPollFailureSnapshot, type KrDailyDisplay } from "./kr-daily-display";
import { getDeskHistorySeries } from "@/lib/api/desk-history";
import { getKrDailyDisplayRange } from "@/lib/api/market";
import { clearWebSessionCaches } from "@/lib/api/web-session";

// AC6 + C for every request that carries after-hours displays (Astra 60f80b65 counterexamples):
// the shared poll, history pages and the visible-range request check the same answer identity,
// and a failed poll send reaches the after view's failure state.
const A = "a".repeat(32), T = Date.parse("2026-11-13T00:00:00Z") / 1000;
const V = (close: number, ver: number): KrDailyDisplay => ({ after_high: close + 5, after_low: 85, after_close: close, reason: "", query_as_of: "2026-11-13T08:00:00Z", quoted_at: null, answer_version: ver, after_obs: { high: close + 5, low: 85, close, quoted_at: null } });
const L: KrDailyDisplay = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null };
const bar = (ts: number, close: number) => ({ ts, date: "", o: 300, h: 310, l: 290, c: 300, v: 100, unsettled: false, daily_display: V(close, 9) });
const body = (stock: string, candles = [bar(T, 900)], extra: Record<string, unknown> = {}) =>
  ({ source: "synthetic", stock_code: stock, venue: "krx", period: "D", after_display_protocol: 2, boot_id: A, current_bar_state: "not_expected", candles, ...extra });
function serve(t: { after: (fn: () => void) => void }, answer: () => Response | Promise<Response>) {
  const original = globalThis.fetch;
  clearWebSessionCaches();
  t.after(() => { globalThis.fetch = original; clearWebSessionCaches(); });
  globalThis.fetch = (async () => answer()) as typeof fetch;
}

test("AC6: another stock's answer is refused by the poll, history and range paths alike", async (t) => {
  serve(t, () => Response.json(body("000660")));
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  await assert.rejects(getDeskHistorySeries({ code: "005930", market: "kr", session: "J", timeframe: "D", before: T + 86400 }));
  await assert.rejects(getKrDailyDisplayRange("005930", "20261113", "20261113"));
});

// Astra r3 R3-1: a stock matches only when stock_code is exactly the code the gateway answers for
// the request (handlers/market_support.go normalizeStockCode): letters are kept, so 0A5930 is
// another stock than 005930 and its rows (close 901) are used on no path.
test("AC6: the answered stock_code must equal the gateway's code for the request exactly", async (t) => {
  const { krGatewayStockCode } = await import("./kr-daily-display");
  assert.deepEqual(["005930", " a005930 ", "5930", "0a5930", "A0A5930", "1234567", "AMZN"].map(krGatewayStockCode),
    ["005930", "005930", "005930", "0A5930", "A0A5930", "", "AMZN"]);
  let answered = "0A5930";
  serve(t, () => Response.json(body(answered, [bar(T, 901)])));
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  await assert.rejects(getDeskHistorySeries({ code: "005930", market: "kr", session: "J", timeframe: "D", before: T + 86400 }));
  await assert.rejects(getKrDailyDisplayRange("005930", "20261113", "20261113"));
  answered = "A005930"; // never what the gateway answers for 005930
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  answered = "005930";
  assert.equal((await sharedKrDailyRequest("005930", "J", "D")).candles[0].daily_display?.after_close, 901);
  assert.equal((await getKrDailyDisplayRange("005930", "20261113", "20261113")).byTime.get(T)?.after_close, 901);
});

// An answer that does not name its stock (a gateway before stock_code was sent) keeps its regular
// rows but carries no after-hours display or boot; it is not a failure either — also for the range
// request (Astra r2 R2-3: an older server's normal answer is no "장후 재조회 실패").
test("AC6: an answer without stock_code keeps its regular rows and no after-hours display", async (t) => {
  const { stock_code: _none, ...unproven } = body("005930", [bar(T, 900)]);
  serve(t, () => Response.json(unproven));
  const poll = await sharedKrDailyRequest("005930", "J", "D");
  assert.deepEqual({ rows: poll.candles.length, display: poll.candles[0].daily_display, protocol: poll.after_display_protocol }, { rows: 1, display: undefined, protocol: undefined });
  const page = await getDeskHistorySeries({ code: "005930", market: "kr", session: "J", timeframe: "D", before: T + 86400 });
  assert.deepEqual(page.officialCandles.map(row => [row.time, row.dailyDisplay]), [[T, undefined]]);
  const range = await getKrDailyDisplayRange("005930", "20261113", "20261113");
  assert.deepEqual({ size: range.byTime.size, meta: range.meta }, { size: 0, meta: {} });
});

// Astra r2 R2-1: a KRX daily request answered with another axis or period is not its answer: none
// of its rows (not even the official close 901) is used, on the poll and on history pages.
test("AC6: an answer naming another axis or period is refused with all its rows", async (t) => {
  let answer = { ...body("005930", [bar(T, 901)]), venue: "nxt" } as Record<string, unknown>;
  serve(t, () => Response.json(answer));
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  await assert.rejects(getDeskHistorySeries({ code: "005930", market: "kr", session: "J", timeframe: "D", before: T + 86400 }));
  answer = { ...body("005930", [bar(T, 901)]), period: "W" };
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  await assert.rejects(getDeskHistorySeries({ code: "005930", market: "kr", session: "J", timeframe: "D", before: T + 86400 }));
  const { period: _none, ...noPeriod } = body("005930", [bar(T, 901)]);
  answer = noPeriod;
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  // Same rule on the other axes and periods the shared poll serves.
  answer = { ...body("005930", [bar(T, 901)]), venue: "krx", period: "W" };
  await assert.rejects(sharedKrDailyRequest("005930", "NX", "W"));
  answer = { ...body("005930", [bar(T, 901)]), venue: "nxt", period: "W" };
  assert.equal((await sharedKrDailyRequest("005930", "NX", "W")).candles[0].c, 300);
});

test("AC6: a history page uses displays only inside the dates it asked for", async (t) => {
  const far = T - 4000 * 86400;
  serve(t, () => Response.json(body("005930", [bar(far, 900), bar(T, 150)])));
  const page = await getDeskHistorySeries({ code: "005930", market: "kr", session: "J", timeframe: "D", before: T + 86400 });
  assert.equal(page.officialCandles.find(row => row.time === T)?.dailyDisplay?.after_close, 150);
  assert.equal(page.officialCandles.find(row => row.time === far)?.dailyDisplay, undefined);
});

test("C: a failed poll send is reported with its send number for the dates the poll answers", async (t) => {
  let next: () => Response = () => Response.json(body("005930", [bar(T - 86400, 140), bar(T, 150)]));
  serve(t, () => next());
  const ok = await sharedKrDailyRequest("005930", "J", "D");
  const before = krPollFailureSnapshot();
  next = () => Response.json({ error: "synthetic poll failure" }, { status: 503 });
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  const failure = krPollFailureSnapshot();
  assert.notEqual(failure, before);
  assert.deepEqual({ code: failure?.code, times: failure?.times, boot: failure?.boot }, { code: "005930", times: [T - 86400, T], boot: null });
  assert.ok(failure!.seq > ok.displaySeq);
  // Folded like a failed range request: marked over the shown value; a later in-progress range
  // answer does not clear it, a later finished one does.
  let kept = keepKrDailyDisplay(NO_KR_AFTER_KEPT, [[T, ok.candles[1].daily_display!, ok.displaySeq, A]], A);
  kept = keepKrDailyDisplay(kept, failure!.times.map(time => [time, KR_RANGE_FAILED, failure!.seq, null] as const), A);
  assert.equal(kept.refreshFailed.has(T), true);
  assert.equal(kept.byTime.get(T)?.d.after_close, 150);
  kept = keepKrDailyDisplay(kept, [[T, L, failure!.seq + 1, A]], A);
  assert.equal(kept.refreshFailed.has(T), true);
  kept = keepKrDailyDisplay(kept, [[T, V(150, 9), failure!.seq + 2, A]], A);
  assert.equal(kept.refreshFailed.has(T), false);
  // A wrong-stock answer and a failure answer are failed sends too; a consumer leaving is not.
  next = () => Response.json(body("000660"));
  await assert.rejects(sharedKrDailyRequest("005930", "J", "D"));
  assert.ok(krPollFailureSnapshot()!.seq > failure!.seq);
  const wrong = krPollFailureSnapshot();
  // An HTTP 200 failure answer is its boot's failure (Astra r2 R2-2: it counts only while that boot
  // is the confirmed one — the chart drops it otherwise); one with no boot names no boot to count for.
  next = () => Response.json(body("005930", [], { error: "core unavailable", boot_id: "b".repeat(32) }));
  await sharedKrDailyRequest("005930", "J", "D");
  assert.ok(krPollFailureSnapshot()!.seq > wrong!.seq);
  assert.deepEqual({ times: krPollFailureSnapshot()!.times, boot: krPollFailureSnapshot()!.boot }, { times: [T - 86400, T], boot: "b".repeat(32) });
  const answered = krPollFailureSnapshot();
  next = () => Response.json(body("005930", [], { error: "core unavailable", after_display_protocol: undefined, boot_id: undefined }));
  await sharedKrDailyRequest("005930", "J", "D");
  assert.equal(krPollFailureSnapshot(), answered);
  const reported = krPollFailureSnapshot();
  const leave = new AbortController();
  globalThis.fetch = ((_input: RequestInfo | URL, init?: RequestInit) => new Promise<Response>((_resolve, reject) =>
    (init?.signal as AbortSignal).addEventListener("abort", () => reject(new DOMException("cancelled", "AbortError")), { once: true }))) as typeof fetch;
  const left = assert.rejects(sharedKrDailyRequest("005930", "J", "D", leave.signal), { name: "AbortError" });
  leave.abort(); await left; await new Promise(resolve => setImmediate(resolve));
  assert.equal(krPollFailureSnapshot(), reported);
});
