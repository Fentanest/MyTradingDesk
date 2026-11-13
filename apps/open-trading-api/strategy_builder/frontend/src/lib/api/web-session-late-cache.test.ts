// Reviewer reproduction (AUTH-04-F2 N1 remainder), kept with its normal expectation.
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { checkWebSession, endWebSession, clearWebSessionCaches, getWebSessionView } from "./web-session";
import { krDeskLiveAdapter } from "../../components/markets/shared/desk/live/kr";
import { buildInvestorSeriesPatch } from "../../components/markets/shared/desk/live/investor";
import { createUsListLoader } from "../../components/markets/shared/desk/live/us-watchlist";
const tick = () => new Promise<void>(r => setImmediate(r));

test("N1 remaining: KR fallback must not refill caches after end, consumer abort and second clear", async (t) => {
 const originalFetch = globalThis.fetch; t.after(() => { globalThis.fetch = originalFetch; clearWebSessionCaches(); });
 const calls: string[] = []; let waitingForQuote = false, masterStarted = false, afterClear = false;
 let releaseMaster!: () => void; const masterGate = new Promise<void>(r => { releaseMaster = r; });
 globalThis.fetch = async (input, init) => {
   const url = String(input); calls.push(`${afterClear ? "after-clear" : "before-clear"} ${url}`);
   if (url === "/auth/status") return Response.json({ configured: true, authenticated: true });
   if (url.includes("/investor-flow/")) return Response.json({ status: "success", data: { flows: [], history: [] } });
   if (url.includes("/realtime/prices?")) {
     waitingForQuote = true;
     return new Promise<Response>((_, reject) => {
       const signal = init?.signal;
       assert.ok(signal, "real client supplies its session cancellation signal");
       signal.addEventListener("abort", () => reject(new DOMException("synthetic aborted fetch", "AbortError")), { once: true });
     });
   }
   if (url.endsWith("/api/symbols/005930")) {
     masterStarted = true; await masterGate;
     // Valid read response after another tab establishes a new cookie session.
     return Response.json({ status: "success", data: { code: "005930", name: "synthetic", exchange: "kospi" } });
   }
   if (url.includes("/investor-time-trend?")) return Response.json({ status: "success", data: { available: true, summary: { individual: 100 }, rows: [{ label: "09:00", time: "090000", investors: { individual: 100 } }] } });
   throw new Error(`unexpected synthetic URL: ${url}`);
 };
 await checkWebSession();
 const consumer = new AbortController();
 const work = krDeskLiveAdapter.fetchFlow!({ code: "005930", session: "J", timeframe: "D", signal: consumer.signal });
 // Observe the cancellation rejection immediately, as the actual domain runner does.
 const completion = assert.rejects(work, { name: "AbortError" });
 for (let i=0; i<100 && !waitingForQuote; i++) await tick();
 assert.ok(waitingForQuote);
 endWebSession("logout");
 consumer.abort(); // useDeskLiveData unmount cleanup
 clearWebSessionCaches(); // SessionProvider post-unmount effect, after all consumer cleanup
 afterClear = true;
 assert.equal(buildInvestorSeriesPatch("K:kospi", "synthetic"), null);
 for (let i=0; i<100 && !masterStarted; i++) await tick();
 releaseMaster();
 await completion;
 const retained = buildInvestorSeriesPatch("K:kospi", "synthetic");
 console.log(JSON.stringify({ view: getWebSessionView(), consumerAborted: consumer.signal.aborted, calls, retainedTimes: retained?.times, retainedFirstValue: retained?.groups[0]?.series[0]?.values[0] }));
 assert.equal(retained, null, "the ended session must not regain the investor data cache after the final clear");
});

test("F2 US loader clear invalidates an in-flight result", async () => {
 let release!: (value: { symbol: string; name: string; exchange: string }[]) => void;
 const loader = createUsListLoader(() => new Promise(r => { release = r; }));
 const pending = loader.load(); loader.clear();
 release([{ symbol: "AAPL", name: "synthetic", exchange: "NAS" }]);
 await assert.rejects(pending, { name: "AbortError" });
 assert.equal(loader.peek(), null);
});

// AUTH-04-F3: the chain guard itself — the session generation changed but this tab is
// authenticated again (re-login elsewhere observed), so reads are allowed; the chain
// started in the old generation must still stop and leave the investor caches empty.
test("AUTH-04-F3 세대가 바뀐 뒤 옛 수급 체인은 후속 조회·캐시 쓰기를 하지 않는다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; clearWebSessionCaches(); });
  const followUps: string[] = [];
  let waitingForQuote = false;
  globalThis.fetch = async (input, init) => {
    const url = String(input);
    if (url === "/auth/status") return Response.json({ configured: true, authenticated: true });
    if (url.includes("/investor-flow/")) return Response.json({ status: "success", data: { flows: [], history: [] } });
    if (url.includes("/realtime/prices?")) {
      waitingForQuote = true;
      return new Promise<Response>((_, reject) => {
        init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")), { once: true });
      });
    }
    followUps.push(url);
    if (url.endsWith("/api/symbols/005930")) return Response.json({ status: "success", data: { code: "005930", name: "synthetic", exchange: "kospi" } });
    if (url.includes("/investor-time-trend?")) return Response.json({ status: "success", data: { available: true, summary: { individual: 100 }, rows: [{ label: "09:00", time: "090000", investors: { individual: 100 } }] } });
    throw new Error(`unexpected synthetic URL: ${url}`);
  };
  await checkWebSession();
  clearWebSessionCaches();
  const work = krDeskLiveAdapter.fetchFlow!({ code: "005930", session: "J", timeframe: "D", signal: new AbortController().signal });
  for (let i = 0; i < 100 && !waitingForQuote; i++) await tick();
  endWebSession("logout");
  await checkWebSession(); // another tab logged in again: authenticated, new generation
  assert.equal(getWebSessionView().state, "authenticated");
  await work;
  assert.deepEqual(followUps, []);
  assert.equal(buildInvestorSeriesPatch("K:kospi", "synthetic"), null);
});
