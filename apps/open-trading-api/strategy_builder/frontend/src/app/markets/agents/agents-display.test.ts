import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { alphaQuotaNotice } from "./agents-display";
import { OperatorAuthDialog } from "./OperatorAuthDialog";

test("UI-069 잔여 배지는 데이터 조회 추정 횟수와 한도 감지를 구분한다", () => {
  const quota = { et_day_calls: 7, rolling_24h_calls: 9, estimated_remaining: 16, authoritative: false as const, rate_limit_detected_at: null };
  assert.equal(alphaQuotaNotice(quota), "분석 데이터 조회 잔여 약 16/25회");
  assert.equal(alphaQuotaNotice({ ...quota, rate_limit_detected_at: "2026-10-13T02:00:00Z" }), "분석 데이터 조회 한도 도달");
  assert.equal(alphaQuotaNotice(null), "분석 데이터 조회 잔여 확인 중");
});

test("UI-067 인증 입력은 관리자 모달을 열 때만 렌더링한다", () => {
  const props = { token: "", onTokenChange: () => {}, onClose: () => {} };
  assert.equal(renderToStaticMarkup(createElement(OperatorAuthDialog, { ...props, open: false })), "");
  const open = renderToStaticMarkup(createElement(OperatorAuthDialog, { ...props, open: true }));
  assert.match(open, /<dialog[^>]*aria-labelledby="agents-auth-title"/);
  assert.match(open, /type="password"/);
  assert.match(open, /인증 해제/);
});
