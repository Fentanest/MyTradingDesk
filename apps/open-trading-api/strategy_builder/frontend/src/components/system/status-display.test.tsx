import assert from "node:assert/strict";
import { test } from "node:test";

import { credentialFailureCount, credentialResultLabel } from "./status-display";

// SW-P16 D47: 10/21 00:4x 운영 응답 — 서비스는 모두 healthy 인데 ls:prod 최근 결과는 http_5xx_failure.
const observed = [
  { id: "kis:prod", configured: true, last_result_class: "success" },
  { id: "ls:prod", configured: true, last_result_class: "http_5xx_failure" },
  { id: "toss:prod", configured: true, last_result_class: "success" },
];

test("credential summary counts the same failure the detail table shows, in user words", () => {
  assert.equal(credentialFailureCount(observed), 1, "summary would claim normal while detail shows a failure");
  assert.equal(credentialResultLabel("http_5xx_failure"), "서버 오류");
  assert.equal(credentialResultLabel("broker_rejected_failure"), "증권사 거부");
  assert.equal(credentialResultLabel("unseen_new_failure"), "실패");
  for (const code of ["http_5xx_failure", "provider_failure", "unseen_new_failure", "success"]) {
    assert.doesNotMatch(credentialResultLabel(code), /[a-z_]{4,}/, `raw code leaked for ${code}`);
  }
});

test("credential summary stays normal when every configured credential last succeeded", () => {
  const healthy = observed.map((item) => ({ ...item, last_result_class: "success" }));
  assert.equal(credentialFailureCount([...healthy, { configured: false, last_result_class: "" }]), 0);
  assert.equal(credentialResultLabel("success"), "정상");
  assert.equal(credentialResultLabel(""), "—");
});

// SW-P16-F1 SY-01: 00:37:55 원문 — 피드 healthy 인데 연결 0번이 status:error·미구독.
test("feed summary drops to degraded when any socket is in error, and stays healthy otherwise", async () => {
  const { feedSummaryState, systemStateLabel } = await import("./status-display");
  const errored = { status: "healthy", sockets: [{ status: "error", connected: true }, { status: "ok", connected: true }] };
  assert.equal(feedSummaryState(errored), "degraded");
  assert.equal(systemStateLabel(feedSummaryState(errored)), "일부 연결 불안정");
  assert.equal(feedSummaryState({ status: "healthy", sockets: [{ status: "ok", connected: false }] }), "degraded");
  assert.equal(feedSummaryState({ status: "healthy", sockets: [{ status: "ok", connected: true }] }), "healthy");
  assert.equal(feedSummaryState(undefined), undefined);
});
