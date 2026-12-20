import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

import { credentialFailureCount, credentialResultLabel } from "./status-display";

test("R4-P3-3 지금 검증 버튼은 보조 소형 버튼 스타일과 줄바꿈 방지를 유지한다", () => {
  const panel = readFileSync(new URL("./SystemStatusPanel.tsx", import.meta.url), "utf8");
  assert.match(
    panel,
    /<button className="ds-btn ds-btn--secondary ds-btn--sm" style=\{\{ whiteSpace: "nowrap" \}\}[\s\S]{0,300}?"지금 검증"/,
  );
});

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

// SW-P16-F3 D47: 보존된 10/21 00:41 KST 응답 — 서비스·시세는 healthy, 자격증명 최근 결과 실패 2건(ls:prod·opendart-tradingagents).
test("header and credential card report the preserved 00:41 failures instead of 정상", async () => {
  const { credentialSummary, systemHeaderState, systemStateLabel } = await import("./status-display");
  const at0041 = [
    { id: "kis:prod", configured: true, last_result_class: "success" },
    { id: "ls:prod", configured: true, last_result_class: "http_5xx_failure" },
    { id: "opendart-tradingagents", configured: true, last_result_class: "provider_failure" },
    { id: "toss:prod", configured: true, last_result_class: "success" },
  ];
  assert.deepEqual(credentialSummary(at0041), { text: "최근 실패 2건", tone: "negative" });
  assert.equal(systemStateLabel(systemHeaderState("healthy", "healthy", at0041)), "점검 필요");
  // 설정됐지만 관측이 없는 자격증명은 정상이 아니라 미확인이다.
  assert.deepEqual(credentialSummary([{ configured: true, last_result_class: "" }, { configured: true, last_result_class: "success" }]), { text: "—", tone: "muted" });
});

test("header stays healthy when every credential and socket is fine", async () => {
  const { credentialSummary, systemHeaderState } = await import("./status-display");
  const ok = [{ configured: true, last_result_class: "success" }, { configured: false, last_result_class: "" }];
  assert.deepEqual(credentialSummary(ok), { text: "정상", tone: "positive" });
  assert.equal(systemHeaderState("healthy", "healthy", ok), "healthy");
  assert.equal(systemHeaderState("healthy", "degraded", ok), "degraded");
});

// ST3: 마지막 관측이 7일을 넘은 실패는 상시 경고가 아니라 「7일 넘은 실패」로 낮춘다(최근 실패는 그대로 경고).
test("failure older than seven days no longer holds the header warning", async () => {
  const { credentialSummary, systemHeaderState } = await import("./status-display");
  const now = Date.parse("2026-11-03T14:00:00Z");
  const stale = [{ configured: true, last_result_class: "provider_failure", last_observed_at: "2026-09-24T03:16:01+09:00" }, { configured: true, last_result_class: "success", last_observed_at: "2026-11-03T13:00:00Z" }];
  assert.deepEqual(credentialSummary(stale, now), { text: "—", tone: "muted" });
  assert.equal(systemHeaderState("healthy", "healthy", stale, now), "healthy");
  const recent = [{ configured: true, last_result_class: "provider_failure", last_observed_at: "2026-11-03T12:00:00Z" }];
  assert.deepEqual(credentialSummary(recent, now), { text: "최근 실패 1건", tone: "negative" });
});


test("socket reservations keep unknown distinct and use the fixed fact observation time", async () => {
  const { socketReservationSummary } = await import("./status-display");
  assert.equal(socketReservationSummary(), "LS 연결 예약 상태 미확인");
  const value = { state: "release_pending", last_observed: { complete: true, occupied: 3, limit: 3, observed_at: "2026-11-13T03:00:00Z" } };
  assert.equal(socketReservationSummary(value), "LS 연결 예약 3/3 · 반환 미확인 · 마지막 관측 2026-11-13 12:00:00 KST");
  assert.equal(socketReservationSummary(structuredClone(value)), socketReservationSummary(value));
  assert.equal(socketReservationSummary({ state: "registered", last_observed: { ...value.last_observed, complete: false, occupied: 0 } }), "LS 연결 예약 수 미확인 · 기동 확인 대기 · 마지막 관측 2026-11-13 12:00:00 KST");
});


test("P3-3 credential summary display explains unobserved/stale dashes without promoting to 정상", async () => {
  const { credentialSummary, formatCredentialSummaryDisplay } = await import("./status-display");
  const unobserved = [{ configured: true, last_result_class: "" }, { configured: true, last_result_class: "success" }];
  assert.equal(credentialSummary(unobserved).text, "—");
  assert.deepEqual(formatCredentialSummaryDisplay(unobserved), { text: "최근 실패 없음 · 미확인 1건", tone: "muted" });
  const now = Date.parse("2026-11-03T14:00:00Z");
  const stale = [{ configured: true, last_result_class: "provider_failure", last_observed_at: "2026-09-24T03:16:01+09:00" }];
  assert.equal(credentialSummary(stale, now).text, "—");
  assert.deepEqual(formatCredentialSummaryDisplay(stale, now), { text: "과거 실패 기록 1건 (2026-09-24)", tone: "muted" });
  const ok = [{ configured: true, last_result_class: "success" }];
  assert.deepEqual(formatCredentialSummaryDisplay(ok), { text: "정상", tone: "positive" });
});

test("R2-5 credential summary display separates recent 7-day failures from old failure records with KST dates", async () => {
  const { credentialSummary, formatCredentialSummaryDisplay, systemHeaderState } = await import("./status-display");
  const now = Date.parse("2026-11-03T14:00:00Z");
  const staleOpenDart = [{
    id: "opendart-tradingagents",
    configured: true,
    last_result_class: "provider_failure",
    last_observed_at: "",
    last_failure_at: "2026-09-23T18:16:01Z",
  }];
  // Fail-closed contract stays intact: old failure is neither a recent failure nor 정상.
  assert.deepEqual(credentialSummary(staleOpenDart, now), { text: "—", tone: "muted" });
  assert.equal(systemHeaderState("healthy", "healthy", staleOpenDart, now), "healthy");
  assert.deepEqual(formatCredentialSummaryDisplay(staleOpenDart, now), {
    text: "과거 실패 기록 1건 (2026-09-24)",
    tone: "muted",
  });

  const recent = [{ configured: true, last_result_class: "provider_failure", last_observed_at: "2026-11-03T12:00:00Z" }];
  assert.deepEqual(credentialSummary(recent, now), { text: "최근 실패 1건", tone: "negative" });
  assert.deepEqual(formatCredentialSummaryDisplay(recent, now), { text: "최근 7일 실패 1건", tone: "negative" });
  const recentByFailureAt = [{ configured: true, last_result_class: "provider_failure", last_observed_at: "", last_failure_at: "2026-11-03T12:00:00Z" }];
  assert.deepEqual(formatCredentialSummaryDisplay(recentByFailureAt, now), { text: "최근 7일 실패 1건", tone: "negative" });

  assert.deepEqual(formatCredentialSummaryDisplay([...recent, ...staleOpenDart], now), {
    text: "최근 7일 실패 1건 · 과거 실패 기록 1건 (2026-09-24)",
    tone: "negative",
  });
  assert.deepEqual(formatCredentialSummaryDisplay([{ configured: true, last_result_class: "" }, ...staleOpenDart], now), {
    text: "최근 실패 없음 · 미확인 1건 · 과거 실패 기록 1건 (2026-09-24)",
    tone: "muted",
  });

  const multipleStale = [
    { configured: true, last_result_class: "provider_failure", last_failure_at: "2026-09-23T18:16:01Z" },
    { configured: true, last_result_class: "http_5xx_failure", last_observed_at: "2026-09-23T18:16:01Z" },
    { configured: true, last_result_class: "provider_failure", last_failure_at: "2026-09-19T15:00:00Z" },
  ];
  assert.deepEqual(formatCredentialSummaryDisplay(multipleStale, now), {
    text: "과거 실패 기록 3건 (2026-09-24 · 2026-09-20)",
    tone: "muted",
  });
  assert.deepEqual(formatCredentialSummaryDisplay([{ configured: true, last_result_class: "success" }]), {
    text: "정상",
    tone: "positive",
  });
});

test("P3-3 socket last tick shows 수신 대기 only for a connected socket with no tick", async () => {
  const { formatSocketLastTick } = await import("./status-display");
  assert.equal(formatSocketLastTick(null, true), "수신 대기");
  assert.equal(formatSocketLastTick(undefined, true), "수신 대기");
  assert.equal(formatSocketLastTick(null, false), "—");
  assert.equal(formatSocketLastTick("2026-11-13T03:00:00Z", true), "2026-11-13 12:00:00 KST");
});
