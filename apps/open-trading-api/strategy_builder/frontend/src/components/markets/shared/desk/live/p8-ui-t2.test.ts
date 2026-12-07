import "@/test-support/network-isolation";
import { domainScopeSession, KR_RULES, US_RULES } from "./market-rules";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import ts from "typescript";
import { responseStillCurrent } from "./chart-check";
import { withDeskRequestTimeout, deskDomainTimeoutMs, DESK_HTTP_TIMEOUT_MS } from "./request-timeout";
import { createMinuteAcquisition } from "@/lib/api/minute-control";
import { toLastKnownQuoteSnapshot } from "./stream";
import { lastRecordedIntradayPatch } from "./today-intraday";
import { HistoryBackfillPending } from "./history-backfill";
import type { LastKnownPriceQuote } from "@/lib/api/market";

function runnerHarness(market: "kr" | "us" = "us") {
 const source = readFileSync(new URL("./useDeskLiveData.ts", import.meta.url), "utf8");
 const start = source.indexOf("  const runDomain = useCallback(");
 const end = source.indexOf("\n  // 정식 경로", start);
 const js = ts.transpile(source.slice(start, end), { target: ts.ScriptTarget.ES2022 });
 const create = new Function("domainScopeSession", "useCallback", "adapter", "apply", "fail", "makeCtx", "TodayResponseFence", "responseStillCurrent", "performance", "window", "document", "HIDDEN_VISIBILITY_STATE", "deskDomainTimeoutMs", "withDeskRequestTimeout", "createMinuteAcquisition", "DESK_HTTP_TIMEOUT_MS", "requestScope", "lastRecordedIntradayPatch", "HistoryBackfillPending", js + ";return runDomain;");
 let context = { code: "AAPL", session: "", timeframe: "D" };
 const applied: string[] = [], failed: string[] = [];
 const browser = { setInterval: () => 1, clearInterval() {}, addEventListener() {}, removeEventListener() {} };
 const doc = { visibilityState: "visible", addEventListener() {}, removeEventListener() {} };
 const run = create(domainScopeSession, (f: unknown) => f, { market, rules: market === "kr" ? KR_RULES : US_RULES, intervals: {} },
  (domain: string) => applied.push(domain), (domain: string) => failed.push(domain), () => ({ ...context }), class {}, responseStillCurrent, performance, browser, doc, "hidden",
  deskDomainTimeoutMs, (signal: AbortSignal, request: (signal: AbortSignal) => Promise<unknown>) => withDeskRequestTimeout(signal, request, 15),
  createMinuteAcquisition, DESK_HTTP_TIMEOUT_MS,
  { get current() { return { identity: context.code, session: context.session, chartIdentity: context.timeframe, executionIdentity: "fixture" }; } }, lastRecordedIntradayPatch, HistoryBackfillPending);
 return { run, applied, failed, setContext: (next: typeof context) => { context = next; } };
}
const flush = () => new Promise<void>(resolve => setImmediate(resolve));

for (const market of ["kr", "us"] as const) test(`${market} actual runner accepts independent replies and rejects old session domains`, async () => {
 const h = runnerHarness(market);
 for (const domain of ["stockInfo", "news", "community", "account", "intraday", "technical", "quote"]) {
  h.setContext({ code: "AAPL", session: "", timeframe: "D" });
  let resolve!: (value: unknown) => void;
  const cleanup = h.run(domain, () => new Promise(r => { resolve = r; }));
  h.setContext({ code: "AAPL", session: "daytime", timeframe: "D" });
  resolve({ overlay: {} }); await flush(); cleanup();
 }
 assert.deepEqual(h.applied, market === "us" ? ["stockInfo", "news", "community", "account", "intraday", "technical"] : ["stockInfo", "news", "community", "account"]);
 assert.deepEqual(h.failed, []);
});

test("P8 T2 actual runner times out ignored abort, ignores late reply and can retry", async () => {
 const h = runnerHarness(); let resolve!: (value: unknown) => void;
 const cleanup = h.run("news", () => new Promise(r => { resolve = r; }));
 await new Promise(r => setTimeout(r, 30));
 assert.deepEqual(h.failed, ["news"]);
 resolve({ overlay: {} }); await flush(); assert.deepEqual(h.applied, []); cleanup();
 const retry = h.run("news", async () => ({ overlay: {} })); await flush(); retry();
 assert.deepEqual(h.applied, ["news"]);
});

test("P8 D4 received close change is display-only and retained for both markets", () => {
 const raw: LastKnownPriceQuote = { kind: "snapshot", market: "us", symbol: "AAPL", quote_axis: "regular", price: 251, change: 1, change_pct: 0.4, source: "daily_close", price_date: "2026-09-18", quoted_at: null, observed_at: null, stale_reason: "official_daily_close", durable_at: null };
 const us = toLastKnownQuoteSnapshot(raw, "us")!;
 assert.equal(us.changeRate, 0.4); assert.equal(us.change, 1); assert.equal(us.ts, 0);
 const kr = toLastKnownQuoteSnapshot({ ...raw, market: "kr", symbol: "005930", quote_axis: "krx" }, "kr")!;
 assert.equal(kr.changeRate, 0.4); assert.equal(kr.change, 1); assert.equal(kr.ts, 0);
 assert.equal(toLastKnownQuoteSnapshot({ ...raw, source: "feed_snapshot" }, "us")!.changeRate, 0.4);
});

test("P8 T2 unavailable book renders a neutral empty note without a ladder or zero totals", async () => {
 const { createElement } = await import("react");
 const { renderToStaticMarkup } = await import("react-dom/server");
 const { DeskOrderBook } = await import("../DeskPanels");
 const { US_PRESENTATION } = await import("../presentation");
 const html = renderToStaticMarkup(createElement(DeskOrderBook, {
  presentation: US_PRESENTATION, asks: undefined, bids: undefined, lastPrice: null,
  status: { phase: "live", reason: "현재 세션의 호가 데이터가 없습니다." },
 }));
 assert.match(html, /현재 세션의 호가 데이터가 없습니다/);
 assert.doesNotMatch(html, /조회 실패|원문 날짜|매도 잔량[^<]*0/);
});
