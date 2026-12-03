import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { ApiError, apiGet } from "../api/client";

test("QA-W-FIX-T: 빈 오류 본문은 한국어 안내, 분류용 상태·원본 payload는 유지한다", async (t) => {
  const fetch = t.mock.method(globalThis, "fetch", async () => new Response(null, { status: 503 }));
  await assert.rejects(apiGet("/api/test"), { statusCode: 503, message: "요청을 처리하지 못했습니다. 잠시 후 다시 시도해 주세요." });
  const payload = { error_code: "outcome_unknown", sent: true, message: "주문 결과를 확인해 주세요." };
  fetch.mock.mockImplementation(async () => new Response(JSON.stringify(payload), { status: 502 }));
  await assert.rejects(apiGet("/api/test"), (error: unknown) => {
    assert.ok(error instanceof ApiError);
    assert.equal(error.statusCode, 502);
    assert.equal(error.payload?.error_code, "outcome_unknown");
    assert.equal(error.payload?.sent, true);
    return true;
  });
});
