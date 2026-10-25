import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { RiskManager } from "../../components/board/builder/editors/RiskManager";
import { DEFAULT_RISK_MANAGEMENT, DEFAULT_POSITION_SIZING } from "../../types/builder";
import { extractErrorMessage, parseJsonResponse, ApiHttpError } from "../../generated/frontend-shared/api/client-core";

test("QA-W-FIX-T: 진입 설정 해제 안내와 청산 설명은 전액 매수·원금 보장을 약속하지 않는다", () => {
  const html = renderToStaticMarkup(createElement(RiskManager, {
    risk: DEFAULT_RISK_MANAGEMENT, positionSizing: DEFAULT_POSITION_SIZING, onChange() {},
  }));
  assert.match(html, /끄면 워치봇 실행 수량 설정을 따릅니다/);
  assert.match(html, /수수료와 가격 변동으로 손실이 날 수 있습니다/);
  assert.doesNotMatch(html, /살 수 있는 만큼 전부|이긴 거래|intraday preset|Stop Loss|Break Even/);
});

test("QA-W-FIX-T: 빈 오류 본문은 한국어 안내, 분류용 상태·원본 payload는 유지한다", async () => {
  assert.equal(await extractErrorMessage(new Response(null, { status: 503 })), "서버에 연결하지 못했습니다. 잠시 후 다시 시도해 주세요.");
  const payload = { error_code: "outcome_unknown", sent: true, message: "주문 결과를 확인해 주세요." };
  await assert.rejects(parseJsonResponse(new Response(JSON.stringify(payload), { status: 502 }), { useApiHttpError: true }), (error: unknown) => {
    assert.ok(error instanceof ApiHttpError);
    assert.equal(error.statusCode, 502);
    assert.equal(error.payload?.error_code, "outcome_unknown");
    assert.equal(error.payload?.sent, true);
    return true;
  });
});
