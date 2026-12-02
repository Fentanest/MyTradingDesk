import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { loadDeskWatchBotRows, mergeDeskWatchlist } from "./useDeskLiveData";
import { toKrQuoteFrame } from "./kr";
import { createQuoteOnlyStore } from "./useQuoteOnlyStream";
import type { LsTickFrame } from "./stream";

test("RT3 rejects missing KRX proof, conflicting business date and conflicting market class", () => {
  const input: LsTickFrame = { code: "005930", price: 100, feed_mode: "krx", tz: "Asia/Seoul",
    trade_time: "100000", date: "20261202", business_date: "20261202", market_cls_code: "2",
    krx_regular_window: true };
  assert.equal(toKrQuoteFrame(input)?.axis, "J");
  for (const override of [
    { feed_mode: undefined }, { business_date: "" }, { business_date: "20261201" },
    { market_cls_code: "" }, { market_cls_code: "3" }, { krx_regular_window: null },
    { krx_regular_window: undefined },
  ]) {
    const frame = toKrQuoteFrame({ ...input, ...override });
    assert.equal(frame?.axis, null, JSON.stringify(override));
    assert.ok(frame);
    assert.equal(frame.tradeTs, null);
  }
});

test("RT3 snapshot initializes display without advancing freshness and repeats have stable identity", () => {
  const key = "kr:NX:open:2026-12-02:005930";
  const store = createQuoteOnlyStore();
  store.reset(key);
  const snapshot = { kind: "snapshot", code: "005930", axis: "NX", price: 100, change: null,
    changeRate: null, strength: null, tradeTime: "", ts: 0, tradingDate: "2026-12-01",
    priceDate: "2026-12-01", source: "feed_snapshot", quotedAt: Date.parse("2026-12-01T01:00:00Z"),
    observedAt: null, durableAt: null, staleReason: "last_known_snapshot" } as const;
  store.applySnapshots([snapshot], "NX", "open", key, true);
  const shown = store.getSnapshot();
  assert.equal(shown.displayByCode?.["005930"].quotedAt, snapshot.quotedAt);
  assert.equal(shown.byCode["005930"], undefined);
  assert.equal(shown.lastFrameAt, 0);
  store.applySnapshots([{ ...snapshot }], "NX", "open", key, true);
  assert.equal(store.getSnapshot(), shown);
});

test("RT3 watch-bot reads reuse authenticated user scopes, merge both workspaces and discard a switched scope", async t => {
  let user = "user-a";
  let fail = false;
  let release: (() => void) | undefined;
  let held: Promise<void> | undefined;
  const previous = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    localStorage: { getItem: (key: string) => key === "kis-auth-user-id" ? user : null },
  } });
  t.after(() => {
    if (previous) Object.defineProperty(globalThis, "window", previous);
    else Reflect.deleteProperty(globalThis, "window");
  });
  const reads: string[] = [];
  t.mock.method(globalThis, "fetch", async (input: string, init: RequestInit) => {
    const url = new URL(input, "http://127.0.0.1:1");
    const headers = new Headers(init.headers);
    const scopedUser = headers.get("x-user-id");
    const live = url.pathname.includes("/live-order/");
    reads.push(`${scopedUser}:${headers.get("x-trade-mode")}:${url.searchParams.get("execution_profile")}`);
    assert.ok(scopedUser === "user-a" || scopedUser === "user-b");
    if (held) await held;
    if (fail) return Response.json({ status: "error" }, { status: 503 });
    const stock = scopedUser === "user-a" ? (live ? "000660" : "051910") : (live ? "035420" : "006400");
    const data = url.pathname.endsWith("/jobs") ? { jobs: [{ id: "active", enabled: true }, { id: "disabled", enabled: false }] } :
      { config: { enabled: true, dry_run: !live, stocks: [
        { code: stock, name: stock }, { code: "005930", name: "삼성전자" },
        { code: "AAPL", name: "Apple", exchange: "NAS" },
      ] } };
    assert.ok(!url.pathname.endsWith("/disabled"));
    return Response.json({ status: "success", data });
  });
  const manual = [{ code: "005930", name: "삼성전자", price: null, rate: null }];
  const signal = new AbortController().signal;
  const rows = await loadDeskWatchBotRows("kr", signal);
  assert.deepEqual(mergeDeskWatchlist("kr", manual, rows)?.map(row => [row.code, row.source, row.botTier]), [
    ["005930", "both", "live"], ["000660", "watch_bot", "live"], ["051910", "watch_bot", "dry"],
  ]);
  held = new Promise<void>(resolve => { release = resolve; });
  const stale = loadDeskWatchBotRows("kr", signal);
  user = "user-b";
  release!();
  held = undefined;
  await assert.rejects(stale, { name: "AbortError" });
  const own = await loadDeskWatchBotRows("kr", signal);
  assert.deepEqual(mergeDeskWatchlist("kr", manual, own)?.map(row => row.code), ["005930", "035420", "006400"]);
  assert.deepEqual([...new Set(reads)].sort(), ["user-a:prod:paper", "user-a:prod:prod", "user-b:prod:paper", "user-b:prod:prod"]);
  const us = await loadDeskWatchBotRows("us", signal);
  assert.deepEqual(mergeDeskWatchlist("us", undefined, us)?.map(row => [row.code, row.botTier]), [["AAPL", "live"]]);
  fail = true;
  assert.deepEqual(mergeDeskWatchlist("kr", manual, await loadDeskWatchBotRows("kr", signal)),
    [{ ...manual[0], source: "watchlist" }]);
});
