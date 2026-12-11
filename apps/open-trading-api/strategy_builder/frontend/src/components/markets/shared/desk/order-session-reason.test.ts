import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { orderUserReason } from "./DeskTradePanel";

test("calendar order-session denials show Korean guidance without internal codes", () => {
  const cases: Array<[string, string]> = [
    ["order_session_unavailable", "현재 거래 시간에는 주문할 수 없습니다."],
    ["order_session_ended", "거래 시간이 종료되어 주문을 전송하지 않았습니다."],
  ];
  for (const [code, message] of cases) {
    for (const reason of [code, `오류 코드: ${code}`]) {
      for (const before of [false, true]) {
        const shown = orderUserReason(reason, before);
        assert.equal(shown, message, reason);
        assert.doesNotMatch(shown, /order_session|_/);
      }
    }
  }
});
