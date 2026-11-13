import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { extractErrorMessage, parseJsonResponse, ApiHttpError } from "../../generated/frontend-shared/api/client-core";

test("QA-W-FIX-T: 빈 오류 본문은 한국어 안내, 분류용 상태·원본 payload는 유지한다", async () => {
  assert.equal(await extractErrorMessage(new Response(null, { status: 503 })), "요청을 처리하지 못했습니다. 잠시 후 다시 시도해 주세요.");
  const payload = { error_code: "outcome_unknown", sent: true, message: "주문 결과를 확인해 주세요." };
  await assert.rejects(parseJsonResponse(new Response(JSON.stringify(payload), { status: 502 }), { useApiHttpError: true }), (error: unknown) => {
    assert.ok(error instanceof ApiHttpError);
    assert.equal(error.statusCode, 502);
    assert.equal(error.payload?.error_code, "outcome_unknown");
    assert.equal(error.payload?.sent, true);
    return true;
  });
});
