import "@/test-support/network-isolation";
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
  assert.equal(overseasSearchNotice({ partial: true, warning: "master load failed: timeout" }), "조회 실패 · 일부 결과만 표시");
  assert.equal(overseasSearchNotice({ stale: true }), "이전 목록");
  assert.equal(overseasSearchNotice({ partial: true, stale: true, master_fetched_at: "2026-10-20T15:02:00Z" }), "일부 결과만 표시 · 이전 목록 · 기준 2026-10-21 00:02");
  assert.equal(overseasSearchNotice({ stale: true, master_fetched_at: "invalid" }), "이전 목록");
  assert.equal(overseasSearchNotice({ warning: "ls master unavailable" }), "조회 실패 · 일부 결과만 표시");
  assert.equal(overseasSearchNotice({ partial: false, stale: false }), null);
});

// The shared retry is covered with both market adapters in api/desk-symbols.test.ts.

test("L124: watchlist and watch bot distinguish partial search causes and keep warnings", async () => {
  const { overseasSearchNotice } = await import("../../app/markets/watchlist/watchlist-preview-model");
  const { watchBotSearchNotice } = await import("../../components/board/watch-bot/workspace-display");
  const master_fetched_at = "2026-10-20T15:02:00Z";
  const warning = "거래소 미확인 1건 — 티커로 검색하면 거래소를 확인합니다";
  const cases = [
    [{ partial: true, stale: false, master_fetched_at }, "일부 결과만 표시 · 입력한 티커를 확인하지 못했습니다"],
    [{ partial: true, stale: false }, "일부 결과만 표시 · 전체 종목 목록을 불러오지 못했습니다"],
    [{ partial: true, stale: true, master_fetched_at }, "일부 결과만 표시 · 이전 목록 · 기준 2026-10-21 00:02"],
    [{ partial: true, warning: "ls overseas symbol master loading" }, "일부 결과만 표시 · 종목 목록을 불러오는 중입니다"],
    [{ partial: true, master_fetched_at, warning }, warning],
    [{ partial: true, warning: "원천 종목 조회 서비스가 응답하지 않습니다" }, "원천 종목 조회 서비스가 응답하지 않습니다"],
    [{ partial: false, stale: false }, null],
  ] as const;

  for (const [result, expected] of cases) {
    assert.equal(overseasSearchNotice(result), expected);
    assert.equal(watchBotSearchNotice(result), expected);
  }
});
