import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { test } from "node:test";
import { readFileSync } from "node:fs";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { MoveSelect, PendingBadge, RealtimeFillNoticeStatus } from "./RealtimeKeyPanel";
import type { RealtimeKeyReport } from "../../lib/api/realtime-keys";

test("notice status retains AS1 rejection after SC1 success ACK", () => {
  const key: RealtimeKeyReport = {
    id: "ls:0", name: "LS #1", active: true, session_limit: 3, sessions_used: 1,
    fill_notice: {
      tr_cds: ["SC1"], registered_at: 1, last_notice_at: 0, session_state: "registered_partial",
      tr_states: { SC1: { state: "registered", rsp_cd: "00000", rsp_msg: "domestic registered", ack_at: 2 }, AS1: { state: "unavailable", rsp_cd: "fixture-denied", rsp_msg: "overseas notice permission denied", ack_at: 1 } },
      last_rsp_cd: "00000", last_rsp_msg: "domestic registered",
    },
  };
  const html = renderToStaticMarkup(createElement(RealtimeFillNoticeStatus, { keyReport: key }));
  assert.match(html, /AS1 사용 불가 \(fixture-denied\): overseas notice permission denied/);
  assert.match(html, /SC1 등록: domestic registered/);
});

test("disconnected notice source is shown as waiting through reconnect failures", () => {
  const key: RealtimeKeyReport = {
    id: "kis:0", name: "한투 #1", active: true, session_limit: 1, sessions_used: 1,
    fill_notice: {
      tr_cds: ["H0STCNI0", "H0GSCNI0"], registered_at: 1700000000000, last_notice_at: 0, session_state: "reconnecting",
      tr_states: { H0STCNI0: { state: "registered", ack_at: 1700000000000 }, H0GSCNI0: { state: "registered", ack_at: 1700000001000 } },
    },
  };
  const html = renderToStaticMarkup(createElement(RealtimeFillNoticeStatus, { keyReport: key }));
  assert.match(html, /H0STCNI0 재연결 대기 \(마지막 등록 시각 /);
  assert.match(html, /H0GSCNI0 재연결 대기 \(마지막 등록 시각 /);
  assert.doesNotMatch(html, /H0STCNI0 등록|H0GSCNI0 등록/);
  const recovered = renderToStaticMarkup(createElement(RealtimeFillNoticeStatus, { keyReport: {
    ...key, fill_notice: { ...key.fill_notice!, session_state: "registered", tr_states: {
      H0STCNI0: { state: "registered", ack_at: 1700000002000 }, H0GSCNI0: { state: "registered", ack_at: 1700000003000 },
    } },
  } }));
  assert.match(recovered, /H0STCNI0 등록 · H0GSCNI0 등록/);
});

test("legacy US KIS pin is explained without offering a KIS target", () => {
  const keys: RealtimeKeyReport[] = [
    { id: "ls:0", provider: "ls", name: "LS #1", active: true, session_limit: 1, session_subscription_budget: 195, sessions_used: 0 },
    { id: "kis:1", provider: "kis", name: "한투 #2", active: true, session_limit: 1, session_subscription_budget: 40, sessions_used: 0 },
  ];
  const assignments = { "us:AAPL": "kis:1" };
  const select = renderToStaticMarkup(createElement(MoveSelect, {
    symbolId: "us:AAPL", label: "AAPL", keys, assignments, busy: false, onMove: () => {},
  }));
  const badge = renderToStaticMarkup(createElement(PendingBadge, { keys, assignments, symbolId: "us:AAPL" }));
  assert.match(select, /value="" selected=""|selected="" value=""/);
  assert.match(select, /value="ls:0"/);
  assert.doesNotMatch(select, /value="kis:1"/);
  assert.match(badge, /미국 주식은 LS증권 전용/);
  assert.doesNotMatch(badge, /이동 대기/);
  const domestic = renderToStaticMarkup(createElement(MoveSelect, {
    symbolId: "kr:005930", label: "005930", keys, assignments: {}, busy: false, onMove: () => {},
  }));
  assert.match(domestic, /value="kis:1"/);
});

test("P3J shows each market slot and masks notice keys", async () => {
  const { RealtimeRegistrationSlots } = await import("./RealtimeKeyPanel");
  const html = renderToStaticMarkup(createElement(RealtimeRegistrationSlots, { session: {
    shard_id: 1, role: "symbols", connected: true, registrations: 4, capacity: 41, budget: 40,
    trade_slots: 0, orderbook_slots: 0, market_slots: 3, symbols: [], slots: [
      { tr_id: "H0STVIC0", tr_key: "20261005", purpose: "VI" },
      { tr_id: "H0STMKO0", tr_key: "005930", purpose: "장운영" },
      { tr_id: "H0STCNI0", tr_key: "fixture-private-id", purpose: "체결통보" },
      { tr_id: "US3", tr_key: "U005930", purpose: "시세" },
    ],
  } }));
  for (const text of ["H0STVIC0", "20261005", "H0STMKO0", "005930", "US3", "등록 4/40칸", "한도 41칸 중 1칸 예약", "등록 키 비공개"]) assert.ok(html.includes(text), text);
  assert.doesNotMatch(html, /fixture-private-id/);
});

test("US unknown counts: absent, empty and null are unknown, never 0", async () => {
  const { parseKnownCount } = await import("./RealtimeKeyPanel");
  assert.equal(parseKnownCount(undefined), null);
  assert.equal(parseKnownCount(""), null);
  assert.equal(parseKnownCount(null), null);
  assert.equal(parseKnownCount("x"), null);
  assert.equal(parseKnownCount("0"), 0);
  assert.equal(parseKnownCount("3"), 3);
});

test("dropped counts: 0 is normal, >0 warns, unknown shows a dash", async () => {
  const { DroppedCounts } = await import("./RealtimeKeyPanel");
  const render = (a: number | null, b: number | null) => renderToStaticMarkup(createElement(DroppedCounts, { droppedRecords: a, socketJournalDropped: b }));
  assert.doesNotMatch(render(0, 0), /ds-down/);
  const warn = render(2, 0);
  assert.match(warn, /ds-down[^>]*>누락 기록 2/);
  assert.doesNotMatch(warn, /ds-down[^>]*>저널 누락/);
  assert.match(render(0, 5), /ds-down[^>]*>저널 누락 5/);
  const unknown = render(null, null);
  assert.ok(unknown.includes("누락 기록 ―") && unknown.includes("저널 누락 ―"));
  assert.doesNotMatch(unknown, /ds-down/);
});

test("BB-FE-043 & BB-FE-030 system panels guard hidden-tab polling with AbortController and scroll wide tables", () => {
  const realtimeSource = readFileSync(new URL("./RealtimeKeyPanel.tsx", import.meta.url), "utf8");
  assert.match(realtimeSource, /new AbortController\(\)/);
  assert.match(realtimeSource, /controller\.abort\(\)/);
  assert.match(realtimeSource, /document\.visibilityState !== "hidden"/);
  assert.match(realtimeSource, /visibilitychange/);

  const statusSource = readFileSync(new URL("./SystemStatusPanel.tsx", import.meta.url), "utf8");
  assert.match(statusSource, /refresh\(controller\.signal\)/);
  assert.match(statusSource, /document\.addEventListener\("visibilitychange"/);
  assert.match(statusSource, /document\.removeEventListener\("visibilitychange"/);

  const reconcileSource = readFileSync(new URL("./OrderReconcilePanel.tsx", import.meta.url), "utf8");
  assert.match(reconcileSource, /className="ds-table-scroll"[\s\S]*?minWidth:\s*620/);
  assert.match(reconcileSource, /className="ds-table-scroll"[\s\S]*?minWidth:\s*720/);
});
