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
  const onCollect = async () => { result.value = await collectOfficialCalendarNow("memory-only-token", "calendar-test-001"); };
  const props = { authorized: true, busy: false, notice: "", onCollect };
  const panel = OfficialCalendarPanel(props);
  const button = panel.props.children.find((child: { type?: string }) => child?.type === "button");
  assert.equal(button.props.disabled, undefined);
  await button.props.onClick();
  assert.deepEqual(captured.map((request) => request.path), ["/api/system/ops/challenges", "/api/system/ops/official-calendar/collect"]);
  assert.ok(captured.every((request) => request.headers.get("authorization") === "Bearer memory-only-token"));
  assert.deepEqual(captured[0].body, { operation_class: "official_calendar_collect", scope: { request_id: "official-calendar" }, idempotency_key: "calendar-test-001" });
  assert.deepEqual(captured[1].body, { idempotency_key: "calendar-test-001", challenge_id: "calendar-challenge" });
  assert.deepEqual(result.value?.official_calendar, status);
  const render = (overrides = {}) => renderToStaticMarkup(createElement(OfficialCalendarPanel, { ...props, ...overrides }));
  assert.match(render(), /공식 달력 지금 수집/);
  assert.match(render({ authorized: false }), /disabled=""/);
  assert.match(render({ busy: true }), /disabled=""[^>]*>공식 달력 수집 진행 중/);
  assert.match(render({ status: { running: true } }), /공식 달력 수집 진행 중/);
  const completed = render({ status, notice: "수집에 실패한 항목이 있습니다." });
  for (const text of ["krx-annual-2026", "성공", "nxt-notice-index", "실패 (transient)", "2026-10-17 09:00:00 KST", 'role="status"']) {
    assert.ok(completed.includes(text), text);
  }
});
