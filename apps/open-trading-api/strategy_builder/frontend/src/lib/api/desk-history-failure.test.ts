import "@/test-support/network-isolation";
import { test } from "node:test";
import assert from "node:assert/strict";
import { getDeskHistorySeries } from "./desk-history";

// 요구 7(복원): 과거 차트 페이지 조회가 부분 실패하면 받은 봉과 함께 실패 사실이 호출자(차트 화면)까지 전달된다.
// 원문: 03663c23^ chart-projection.test.ts 「older history reject the same nonempty failure」 (실패 시 /과거 시세 조회 실패/ 로 알림).
// 알려진 실패(결함 R7-HISTORY): desk-history.ts historyView 가 view.partialNote 를 버려 DeskChartPanel 은 실패를 성공으로 합친다.
test("older-page partial failure keeps received bars AND hands the failure notice to the caller", async () => {
  const previous = globalThis.fetch;
  try {
    globalThis.fetch = async () => Response.json({ symbol: "010150", period: "D", venue: "unified", candles: [{ ts: 1786060800, o: 100, h: 102, l: 99, c: 101, v: 2, finality: "provisional", provisional: true }],
      current_bar_state: "not_expected", current_bar_ts: null, live_leg_outcome: "no_row", error: "provider failure", empty_kind: null });
    const series = await getDeskHistorySeries({ code: "010150", market: "kr", session: "UN", timeframe: "D", before: 1786147200 });
    assert.equal(series.candles[0].close, 101, "received rows are kept");
    const notice = (series as unknown as { partialNote?: string }).partialNote ?? "";
    assert.match(notice, /조회 실패/, "failure must reach the user, not be merged as success");
  } finally {
    globalThis.fetch = previous;
  }
});
