import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { formatMutationErrorMessage } from "./mutation-error";

const SOR_MESSAGE =
  "토스 계좌의 투자자지시 거래소를 통합(SOR)으로 설정해야 주문할 수 있습니다.";

test("토스 SOR 미설정 코드를 사용자 조치 문구로 번역한다", () => {
  assert.equal(
    formatMutationErrorMessage(
      {
        status: "error",
        message: "증권사가 주문을 거절했습니다",
        broker_code: "investor-exchange-not-integrated",
        error_code: "upstream_rejected",
      },
      "주문 접수에 실패했습니다",
    ),
    `${SOR_MESSAGE}\n오류 코드: upstream_rejected\n증권사 코드: investor-exchange-not-integrated`,
  );
  assert.equal(
    formatMutationErrorMessage(
      { error_code: "investor-exchange-not-integrated" },
      "주문 정정에 실패했습니다",
    ),
    `${SOR_MESSAGE}\n오류 코드: investor-exchange-not-integrated`,
  );
});

test("알 수 없는 주문 오류는 기존 진단 계약을 유지한다", () => {
  assert.equal(
    formatMutationErrorMessage(
      {
        message: "broker rejected",
        hint: "계좌 상태를 확인하세요",
        retryable: false,
      },
      "주문 실패",
    ),
    "broker rejected\n안내: 계좌 상태를 확인하세요\n재시도 가능: 아니오",
  );
});

test("LS 응답 유실은 결과 미확정과 재주문 금지를 그대로 표시한다", () => {
  assert.equal(
    formatMutationErrorMessage(
      {
        message: "LS 주문 전송 후 브로커 응답을 확인하지 못해 결과가 미확정입니다.",
        hint: "같은 주문을 다시 보내지 말고 LS 주문·체결 내역을 먼저 확인해 주세요.",
        retryable: false,
        error_code: "result_indeterminate",
      },
      "주문 실패",
    ),
    "LS 주문 전송 후 브로커 응답을 확인하지 못해 결과가 미확정입니다.\n" +
      "안내: 같은 주문을 다시 보내지 말고 LS 주문·체결 내역을 먼저 확인해 주세요.\n" +
      "재시도 가능: 아니오\n오류 코드: result_indeterminate",
  );
});

test("표준 details 안의 legacy broker code도 기존 주문 분기로 전달한다", () => {
  assert.equal(
    formatMutationErrorMessage(
      {
        code: "validation_error",
        message: "broker rejected",
        details: { error_code: "investor-exchange-not-integrated" },
      },
      "주문 실패",
    ),
    `${SOR_MESSAGE}\n오류 코드: investor-exchange-not-integrated`,
  );
});

test("네 증권사의 구조화 거절 코드를 처리 코드와 구분해 보존한다", () => {
  for (const broker_code of ["APBK0952", "1700", "01234", "investor-exchange-not-integrated"]) {
    for (const nested of [false, true]) {
      const detail = { status: "error", sent: true, outcome: "rejected", error_code: "upstream_rejected", broker_code, message: "증권사가 주문을 거절했습니다", retryable: false };
      const payload = nested ? { code: "upstream_error", details: detail } : detail;
      const rendered = formatMutationErrorMessage(payload, "주문 실패");
      assert.match(rendered, /오류 코드: upstream_rejected/);
      assert.ok(rendered.includes(`증권사 코드: ${broker_code}`));
      if (broker_code === "investor-exchange-not-integrated") assert.ok(rendered.includes(SOR_MESSAGE));
    }
  }
  const unknown = formatMutationErrorMessage({ error_code: "result_indeterminate", broker_code: "investor-exchange-not-integrated", message: "주문 결과를 확인하지 못했습니다" }, "");
  assert.ok(!unknown.includes(SOR_MESSAGE));
});
