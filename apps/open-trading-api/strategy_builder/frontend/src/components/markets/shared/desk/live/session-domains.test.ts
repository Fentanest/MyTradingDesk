import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import ts from "typescript";
import { KR_RULES, US_RULES, domainScopeSession } from "./market-rules";
import { resetDomainsForSessionChange } from "./session-overlay";
import { buildEmptyDeskLiveStatus, type DeskLiveOverlay } from "./types";
import { TodayResponseFence } from "./today-intraday";
import { responseStillCurrent } from "./chart-check";
import { deskDomainTimeoutMs, withDeskRequestTimeout } from "./request-timeout";
const source = readFileSync(new URL("./useDeskLiveData.ts", import.meta.url), "utf8");
function body(startText: string, endText: string) {
  const start = source.indexOf(startText), end = source.indexOf(endText, start);
  assert.ok(start > 0 && end > start);
  return ts.transpile(source.slice(start, end), { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None });
}
const overlay = { technical: { rating: "hold" }, flow: { summary: "old" }, peers: [{ code: "A" }],
  news: [], candles: [], account: { balance: 10 } } as unknown as DeskLiveOverlay;

test("domain reset preserves all-session and unrelated data/status without mutation", () => {
  const status = buildEmptyDeskLiveStatus();
  status.technical = { origin: "live", loading: true, error: "old" };
  status.flow = { origin: "live", error: "old" };
  const original = structuredClone({ overlay, status });
  for (const rules of [KR_RULES, US_RULES]) {
    const reset = resetDomainsForSessionChange(overlay, status, rules);
    for (const domain of ["technical", "flow"] as const) {
      const scoped = domainScopeSession(rules, domain, { code: "A", session: "J", timeframe: "D" }) !== "all";
      assert.equal(reset.overlay[domain], scoped ? undefined : overlay[domain]);
      assert.deepEqual(reset.status[domain], scoped ? { origin: "sample" } : status[domain]);
    }
    assert.equal(reset.overlay.peers, rules === KR_RULES ? undefined : overlay.peers);
    for (const key of ["news", "candles", "account"] as const) assert.equal(reset.overlay[key], overlay[key]);
    assert.equal(reset.status.account, status.account);
  }
  assert.deepEqual({ overlay, status }, original);
  assert.equal(resetDomainsForSessionChange(overlay, status, { ...US_RULES, sessionDomains: ["technical"] }).overlay.technical, undefined);
});

test("actual hook session block clears once on transition and never on same-session ticks", () => {
  const run = new Function("useState", "session", "setLiveState", "EMPTY_LIVE_STATE", "adapter", "sparkStore", "setSparkNote", "resetDomainsForSessionChange", "overlay", "status", "rules", "setOverlay", "setStatus", body("  const [lastSession, setLastSession]", "\n  // 인터벌 콜백"));
  for (const [rules, initial, next] of [[KR_RULES, "J", "NX"], [US_RULES, "premarket", "regular"]] as const) {
    let last: string = initial, clears = 0, resets = 0;
    let currentOverlay = overlay, currentStatus = buildEmptyDeskLiveStatus();
    const render = (session: string) => run(() => [last, (s: string) => { last = s; }], session,
      () => clears++, {}, { sparkSeedSessionScoped: true }, { clear: () => {} }, () => {}, resetDomainsForSessionChange,
      currentOverlay, currentStatus, rules, (update: (prev: DeskLiveOverlay) => DeskLiveOverlay) => { currentOverlay = update(currentOverlay); resets++; },
      (update: (prev: typeof currentStatus) => typeof currentStatus) => { currentStatus = update(currentStatus); });
    render(initial); assert.equal(resets, 0);
    render(next); assert.equal(resets, 1); assert.equal(clears, 1);
    const retained = currentOverlay;
    render(next); assert.equal(resets, 1); assert.equal(currentOverlay, retained);
    assert.equal(currentOverlay.technical, rules === KR_RULES ? undefined : overlay.technical);
  }
});

test("actual runner rejects KR late session replies and accepts US all-session replies", async () => {
  const create = new Function("domainScopeSession", "useCallback", "adapter", "apply", "fail", "makeCtx", "TodayResponseFence", "responseStillCurrent", "performance", "window", "document", "HIDDEN_VISIBILITY_STATE", "requestScope", "deskDomainTimeoutMs", "withDeskRequestTimeout", body("  const runDomain = useCallback(", "\n  // 정식 경로") + ";return runDomain;");
  const browser = { setTimeout: () => 1, clearTimeout: () => {}, setInterval: () => 1, clearInterval: () => {}, addEventListener: () => {}, removeEventListener: () => {} };
  const doc = { visibilityState: "visible", addEventListener: () => {}, removeEventListener: () => {} };
  for (const [market, rules, initial, next] of [["kr", KR_RULES, "J", "NX"], ["us", US_RULES, "premarket", "regular"]] as const) {
    for (const domain of ["technical", "flow"] as const) {
      const context = { code: "A", session: initial as string, timeframe: "D" };
      let applied = 0, failed = 0;
      const scope = { get current() { return { identity: "A", session: context.session, flowActive: true }; } };
      const runner = create(domainScopeSession, (f: unknown) => f, { market, rules, intervals: {} }, () => applied++, () => failed++, () => ({ ...context }), TodayResponseFence, responseStillCurrent, performance, browser, doc, "hidden", scope, deskDomainTimeoutMs, withDeskRequestTimeout);
      for (const reject of [false, true]) {
        context.session = initial;
        let complete!: (v: unknown) => void, failure!: (e: Error) => void;
        const cleanup = runner(domain, () => new Promise((resolve, reject) => { complete = resolve; failure = reject; }));
        context.session = next;
        if (reject) failure(new Error("old session failure")); else complete({ overlay });
        await new Promise<void>(resolve => setImmediate(resolve));
        cleanup();
      }
      assert.equal(applied, market === "kr" ? 0 : 1);
      assert.equal(failed, market === "kr" ? 0 : 1);
    }
  }
});
