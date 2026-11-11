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
