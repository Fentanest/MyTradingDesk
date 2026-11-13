import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { apiGet, screenText } from "./client";
import { watchBotErrorMessage } from "../../components/board/watch-bot/workspace-display";

// QA-W-FIX-A 02: a non-envelope error body ({"error":{"code","message"}}) used to
// reach the screen as raw JSON because its Korean message passed the Korean filter.
test("비정형 오류 본문은 원문 JSON 대신 안쪽 한국어 문구만 화면에 남는다", async () => {
  const previousFetch = globalThis.fetch;
  globalThis.fetch = (async () => new Response(
    JSON.stringify({ error: { code: "qa_fixture_unavailable", message: "합성 응답 미제공" } }),
    { status: 503, headers: { "content-type": "application/json" } },
  )) as typeof fetch;
  try {
    const error = await apiGet("/api/watch-bot/dashboard").then(() => null, (reason: unknown) => reason);
    assert.ok(error instanceof Error);
    assert.equal(error.message, "합성 응답 미제공");
    assert.equal(watchBotErrorMessage(error, "작업 목록 조회 실패"), "합성 응답 미제공");
  } finally {
    globalThis.fetch = previousFetch;
  }
  // 다른 경로로 들어온 원문 JSON·HTML 도 화면 문구로 통과하지 않는다.
  assert.equal(screenText('{"error":{"message":"합성 응답 미제공"}}', "대체"), "대체");
  assert.equal(screenText("<html><body>502 Bad Gateway</body></html>", "대체"), "대체");
  assert.equal(screenText("[EGW00201] 초당 거래건수를 초과하였습니다.", "대체"), "초당 거래건수를 초과하였습니다.");
});
