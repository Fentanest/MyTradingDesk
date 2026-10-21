import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../api/client";
import { loadWatchlists, watchlistErrorText } from "../../app/markets/watchlist/watchlist-preview-model";

// SW-P16 D43: 저장 POST 가 네트워크에서 끊기면 브라우저 원문 「Failed to fetch」가 화면에 나갔다.
test("watchlist errors never surface browser or gateway raw text", async () => {
  assert.equal(watchlistErrorText(new TypeError("Failed to fetch")), "서버에 연결하지 못했습니다");
  assert.equal(watchlistErrorText(new ApiError(500, "trend recorder not configured")), "서버가 처리하지 못했습니다");
  const original = globalThis.fetch;
  globalThis.fetch = async () => { throw new TypeError("Failed to fetch"); };
  try {
    await assert.rejects(loadWatchlists(), (error: Error) => {
      assert.equal(error.message, "서버에 연결하지 못했습니다");
      return true;
    });
  } finally {
    globalThis.fetch = original;
  }
});

test("watchlist load still returns both lists when the gateway answers", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async (input) => Response.json({ status: "success", data: {
    market: String(input).includes("overseas") ? "overseas" : "domestic", configured: true, count: 0, entries: [],
  } });
  try {
    const bundle = await loadWatchlists();
    assert.equal(bundle.domesticConfigured, true);
    assert.equal(bundle.overseasConfigured, true);
    assert.deepEqual(bundle.overseas, []);
  } finally {
    globalThis.fetch = original;
  }
  assert.equal(watchlistErrorText(new ApiError(400, "invalid domestic watchlist payload")), "요청이 거부되었습니다");
});

// SW-P16-F1 WL-02·WL-04·검색 문구.
test("watchlist display hides internal sector markers, exchange codes and English search warnings", async () => {
  const { exchangeDisplayName, overseasSearchNotice, watchlistSectorText, overseasRow } = await import("../../app/markets/watchlist/watchlist-preview-model");
  // 운영 GET 의 IBM 저장값 그대로.
  const ibm = overseasRow({ symbol: "IBM", name: "IBM", exchange: "NYS", sector: "LS VERIFIED TICKER" } as never);
  assert.equal(ibm.sector, null);
  assert.equal(ibm.exchange, "뉴욕");
  assert.equal(watchlistSectorText("빅테크"), "빅테크");
  assert.equal(exchangeDisplayName("NAS"), "나스닥");
  assert.equal(exchangeDisplayName("KOSDAQ"), "코스닥");
  assert.equal(overseasSearchNotice({ partial: true, warning: "master load failed: timeout" }), "일부 결과만 표시");
  assert.equal(overseasSearchNotice({ stale: true }), "이전 목록");
  assert.equal(overseasSearchNotice({ partial: true, stale: true, master_fetched_at: "2026-10-20T15:02:00Z" }), "일부 결과만 표시 · 이전 목록 · 기준 2026-10-21 00:02");
  assert.equal(overseasSearchNotice({ stale: true, master_fetched_at: "invalid" }), "이전 목록");
  assert.equal(overseasSearchNotice({ warning: "ls master unavailable" }), "조회 실패 · 일부 결과만 표시");
  assert.equal(overseasSearchNotice({ partial: false, stale: false }), null);
});

// P8 재검수 화면 몫: 늦은 확인을 뺀 첫 응답(partial)이 「결과 없음」으로 굳지 않는다.
test("partial overseas search is shown, retried once with the same keyword and replaced", async () => {
  const { searchOverseasWithPartialRetry } = await import("../../app/markets/watchlist/watchlist-preview-model");
  const responses = [
    { entries: [], partial: true },
    { entries: [{ symbol: "IBM", name: "IBM", exchange: "NYS", sector: "" }], partial: false },
  ];
  let calls = 0;
  let pending: (() => void) | undefined;
  const shown: number[] = [];
  await searchOverseasWithPartialRetry(
    async () => responses[calls++] as never,
    (result) => shown.push(result.entries.length),
    () => false,
    (run) => { pending = run; },
  );
  assert.deepEqual(shown, [0], "partial result is shown first");
  pending!();
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(calls, 2);
  assert.deepEqual(shown, [0, 1], "retry result must replace the partial one");

  // 다시 받은 것도 partial 이면 거기서 멈춘다(무한 반복 금지). 검색어가 바뀐 뒤 도착한 응답은 버린다.
  let partialCalls = 0;
  const scheduled: (() => void)[] = [];
  await searchOverseasWithPartialRetry(async () => { partialCalls += 1; return { entries: [], partial: true } as never; }, () => {}, () => false, (run) => scheduled.push(run));
  scheduled.shift()!();
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(partialCalls, 2);
  assert.equal(scheduled.length, 0, "a second partial must not schedule another retry");
  let cancelled = false;
  const late: number[] = [];
  await searchOverseasWithPartialRetry(async () => ({ entries: [], partial: true }) as never, (r) => late.push(r.entries.length), () => cancelled, (run) => { cancelled = true; run(); });
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.deepEqual(late, [0]);
});

test("complete overseas search is not retried", async () => {
  const { searchOverseasWithPartialRetry } = await import("../../app/markets/watchlist/watchlist-preview-model");
  let calls = 0;
  await searchOverseasWithPartialRetry(async () => { calls += 1; return { entries: [], partial: false } as never; }, () => {}, () => false, () => assert.fail("complete result must not schedule a retry"));
  assert.equal(calls, 1);
});
