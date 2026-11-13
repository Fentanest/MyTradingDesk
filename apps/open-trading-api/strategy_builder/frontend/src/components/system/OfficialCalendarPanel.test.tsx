import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { OfficialCalendarPanel } from "./OfficialCalendarPanel";
import { collectOfficialCalendarNow } from "../../lib/api/system-status";

test("calendar button binds authenticated collection and shows busy/source results", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  const captured: Array<{ path: string; headers: Headers; body: unknown }> = [];
  const status = { running: false, last_attempt: "2026-10-18T00:00:00Z", sources: {
    "krx-annual-2026": { state: "verified", last_success: "2026-10-18T00:00:00Z" },
    "nxt-notice-index": { state: "transient", last_success: "2026-10-17T00:00:00Z" },
  } };
  globalThis.fetch = async (input, init) => {
    captured.push({ path: new URL(String(input)).pathname, headers: new Headers(init?.headers), body: JSON.parse(String(init?.body)) });
    return Response.json(captured.length === 1 ? { challenge_id: "calendar-challenge" } : {
      request_id: "calendar-request", result_class: "partial_failure", official_calendar: status,
    });
  };
  const result: { value?: Awaited<ReturnType<typeof collectOfficialCalendarNow>> } = {};
  const onCollect = async () => { result.value = await collectOfficialCalendarNow("calendar-test-001"); };
  const props = { authorized: true, busy: false, notice: "", onCollect };
  const panel = OfficialCalendarPanel(props);
  const button = panel.props.children.find((child: { type?: string }) => child?.type === "button");
  assert.equal(button.props.disabled, undefined);
  await button.props.onClick();
  assert.deepEqual(captured.map((request) => request.path), ["/api/system/ops/challenges", "/api/system/ops/official-calendar/collect"]);
  assert.ok(captured.every((request) => request.headers.get("authorization") === null && request.headers.get("x-wts-request") === "1"));
  assert.deepEqual(captured[0].body, { operation_class: "official_calendar_collect", scope: { request_id: "official-calendar" }, idempotency_key: "calendar-test-001" });
  assert.deepEqual(captured[1].body, { idempotency_key: "calendar-test-001", challenge_id: "calendar-challenge" });
  assert.deepEqual(result.value?.official_calendar, status);
  const render = (overrides = {}) => renderToStaticMarkup(createElement(OfficialCalendarPanel, { ...props, ...overrides }));
  assert.match(render(), /외부 달력 지금 받기/);
  assert.match(render({ authorized: false }), /disabled=""/);
  assert.match(render({ busy: true }), /disabled=""[^>]*>외부 달력 받는 중/);
  assert.match(render({ status: { running: true } }), /외부 달력 받는 중/);
  const completed = render({ status, notice: "수집에 실패한 항목이 있습니다." });
  for (const text of ["한국거래소 2026년 휴장일", "성공", "넥스트레이드 공지", "실패 (일시 오류", "2026-10-17 09:00:00 KST", 'role="status"']) {
    assert.ok(completed.includes(text), text);
  }
  // SW-P16-F1 SY-05: 내부 수집 식별자·영문 상태는 화면에 내지 않는다.
  assert.doesNotMatch(completed, /krx-annual-2026|nxt-notice-index|transient/);
});

test("calendar source names cover the operational identifiers without leaking them", async () => {
  const { officialSourceLabels } = await import("./OfficialCalendarPanel");
  // 10/21 운영 응답의 실제 식별자 표본.
  const ids = ["kasi-annual-2025", "krx-rule-210228704", "krx-rule-330007789", "nxt-file-13-1", "nxt-notice-44", "nxt-reg-list-1", "rules_pdf.pdf", "krx-monitor-times", "nxt-bylaw", "unknown-new-id"];
  const labels = officialSourceLabels(ids);
  assert.deepEqual(labels.slice(0, 3), ["천문연구원 2025년 공휴일", "한국거래소 규정 1", "한국거래소 규정 2"]);
  assert.equal(labels.at(-1), "기타 출처");
  for (const label of labels) assert.doesNotMatch(label, /[a-z_]{3,}|\.pdf|-\d/, label);
});


test("external calendar scopes keep readable labels and held/stale states", () => {
  const rendered = renderToStaticMarkup(createElement(OfficialCalendarPanel, {
    authorized: true, busy: false, notice: "", onCollect: () => {},
    status: { running: false, sources: {
      "krx/2026": { state: "stale" },
      "nxt/2027": { state: "verified" },
      "nyse/2026": { state: "verified" },
      "nasdaq/2027": { state: "held" },
    } },
  }));
  for (const text of ["한국거래소 2026년", "넥스트레이드 2027년", "뉴욕증권거래소 2026년", "나스닥 2027년", "오래됨", "미확인", "마지막 유효 확인"]) {
    assert.ok(rendered.includes(text), text);
  }
  assert.doesNotMatch(rendered, /krx\/2026|nxt\/2027|nyse\/2026|nasdaq\/2027|stale|held|valid/);
});
