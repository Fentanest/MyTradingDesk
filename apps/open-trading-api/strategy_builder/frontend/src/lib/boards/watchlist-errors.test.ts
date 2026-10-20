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
