import "@/test-support/network-isolation";
/**
 * R57-35: 세션이 바뀌어도 미장 마지막 등락률은 보존되지만(사용자 결정),
 * 보존값은 원래 축·거래일을 그대로 달고 있어 새 세션의 실시간 값으로 표시되지 않아야 한다.
 * 출처 문구 규칙(db52a8a3): 체결 시각이 있으면 「<축> 체결 · 마지막 체결 · <원래 시각>」, 없을 때만 「<축> 기록 · …」.
 */
import test from "node:test";
import assert from "node:assert/strict";
import { createQuoteOnlyStore, quoteSourceLabel } from "./useQuoteOnlyStream";
import type { DeskLiveQuoteSnapshot } from "./types";

function keptAfterSessionChange(quotedAt: number | null) {
  const store = createQuoteOnlyStore();
  const key = "us:regular:open:2026-10-20:AAPL";
  store.reset(key);
  const q: DeskLiveQuoteSnapshot = { kind: "snapshot", code: "AAPL", price: 100, change: 1, changeRate: 1, strength: null, tradingDate: "2026-10-20", tradeTime: "10:00:00", ts: 0, axis: "regular", priceDate: "2026-10-20", quotedAt, observedAt: null, source: "durable", staleReason: "", durableAt: null };
  store.applySnapshots([q], "regular", "open", key);
  store.reset("us:after:open:2026-10-20:AAPL");
  const kept = store.getSnapshot().byCode.AAPL;
  assert.equal(kept.changeRate, 1);
  assert.equal(kept.change, 1);
  assert.equal(kept.price, 100);
  // 원래 축·거래일을 그대로 달고, 새 세션의 실시간 수신값(live_tick·수신 시각)으로 바뀌지 않는다.
  assert.equal(kept.axis, "regular");
  assert.equal(kept.priceDate, "2026-10-20");
  assert.equal(kept.quotedAt, quotedAt);
  assert.equal(kept.kind, "snapshot");
  assert.equal(kept.ts, 0);
  return kept;
}

test("R57-35 세션 변경 뒤 보존된 등락률은 원래 축 이름과 원래 체결 시각으로 '정규장 체결'이라 표시된다", () => {
  const quotedAt = Date.UTC(2026, 9, 20, 14, 0, 0); // 2026-10-20 10:00:00 ET(EDT) 정규장 체결
  const kept = keptAfterSessionChange(quotedAt);
  assert.equal(quoteSourceLabel(kept, "us", "after"), "정규장 체결 · 마지막 체결 · 2026. 10. 20. 10:00:00 ET");
});

test("R57-35 체결 시각이 없는 보존값은 원래 축 이름과 거래일로 '정규장 기록'이라 표시된다", () => {
  const kept = keptAfterSessionChange(null);
  assert.equal(quoteSourceLabel(kept, "us", "after"), "정규장 기록 · 시세 기준 · 2026-10-20 · 체결 시각 미제공");
});
