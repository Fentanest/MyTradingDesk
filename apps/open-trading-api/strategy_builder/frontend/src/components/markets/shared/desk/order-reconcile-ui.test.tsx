import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import type { OrderReconcileStatus, ReconcileOperationDTO } from "@/lib/api/order-reconcile";
import {
  deskOpenQuantity,
  deskReconcileRows,
  mergeDeskOrdersWithReconcile,
  reconcileBlocksSend,
  reconcileContextKey,
  reconcileExecutionHeaders,
  reconcileNotices,
  reconcileQueryNote,
  reconcileStatusIsNewer,
  reconcileSymbolLock,
  runReconcileCheck,
  safeReconcileLabel,
} from "./order-reconcile-view";
import { DeskReconcileNotices, DeskReconcileOperations } from "./order-reconcile-ui";
import { KR_PRESENTATION } from "./presentation";
import type { DeskOrder } from "./types";

const baseline = "2026-12-11T09:00:00Z";

function operation(patch: Partial<ReconcileOperationDTO> = {}): ReconcileOperationDTO {
  return {
    operation_id: "op_unresolved",
    operation: "new",
    actor: "manual",
    symbol: "005930",
    side: "BUY",
    quantity: "10",
    price: "70000",
    order_no: "",
    original_order_no: "",
    state: "response_recorded",
    reconcile_status: "unresolved",
    order_state: "unknown",
    status_label: "주문 결과 미확인",
    query_status: "idle",
    resumable: false,
    operator_closed: false,
    reservation_status_label: null,
    created_at: baseline,
    last_query_at: "2026-12-11T09:00:05Z",
    last_success_at: null,
    revision: 1,
    ...patch,
  };
}

function status(patch: Partial<OrderReconcileStatus> = {}): OrderReconcileStatus {
  return {
    status: "success",
    market: "kr",
    provider: "kis",
    profile: "prod",
    account_ref: "a1b2c3d4e5f60708",
    server_time: baseline,
    query_status: "idle",
    last_query_at: baseline,
    last_success_at: baseline,
    query_error_label: null,
    connection_halt: { halted: false, generation: 0, reason_label: null, resumable: false, halted_at: null },
    symbol_locks: [],
    operations: [],
    ...patch,
  };
}

function order(patch: Partial<DeskOrder> = {}): DeskOrder {
  return {
    time: "09:00",
    side: "매수",
    priceType: "지정가",
    price: 70000,
    qty: 10,
    openQty: 10,
    fromPending: true,
    status: "접수",
    orderNo: "0000111",
    code: "005930",
    ...patch,
  };
}

// ── D1: 대사 확정(resumable)만으로 자동 해제하지 않는다 ────────────────────
test("D1: 확정·재개 가능 잠금은 유지되고 화면에는 관리자 재개 대기로만 표시된다", () => {
  const confirmed = status({
    server_time: "2026-12-11T09:00:30Z",
    symbol_locks: [{
      scope_key: "kis|prod|a1b2c3d4e5f60708|kr|005930",
      symbol: "005930",
      locked: true,
      resumable: true,
      generation: 7,
      status_label: "확정 · 재개 가능",
      locked_at: baseline,
      unresolved_count: 0,
    }],
  });
  // 서버가 잠금을 유지하는 한 화면 모델도 잠금이다 — 조회 200 으로 자동 해제하지 않는다.
  assert.equal(reconcileSymbolLock(confirmed, "005930")?.locked, true);
  const notices = reconcileNotices(confirmed, "005930");
  assert.equal(notices.length, 1);
  assert.equal(notices[0].label, "확정 · 재개 가능");
  assert.equal(notices[0].resumable, true);
  assert.equal(notices[0].generation, 7);
  const html = renderToStaticMarkup(createElement(DeskReconcileNotices, { notices }));
  assert.match(html, /확정 · 재개 가능/);
  assert.match(html, /관리자 명시 재개 대기/);
  assert.doesNotMatch(html, /result_indeterminate|n18_|trace|HTTP 5\d\d/);
});

// ── D2: 연결 정지와 종목 잠금 분리, 다른 종목/취소 영향 분리 ────────────────
test("D2: 증권사 연결 정지와 해당 종목 잠금을 분리하고 다른 종목에는 종목 배너를 내지 않는다", () => {
  const halted = status({
    connection_halt: { halted: true, generation: 3, reason_label: "증거 손상", resumable: false, halted_at: baseline },
    symbol_locks: [{
      scope_key: "kis|prod|a1b2c3d4e5f60708|kr|005930",
      symbol: "005930",
      locked: true,
      resumable: false,
      generation: 2,
      status_label: "주문 결과 미확인",
      locked_at: baseline,
      unresolved_count: 1,
    }],
  });
  const same = reconcileNotices(halted, "005930");
  assert.deepEqual(same.map((notice) => notice.kind), ["connection_halt", "symbol_lock"]);
  assert.match(same[1].detail, /취소는 계속할 수 있습니다/);
  const other = reconcileNotices(halted, "000660");
  assert.deepEqual(other.map((notice) => notice.kind), ["connection_halt"]);
  assert.equal(reconcileSymbolLock(halted, "000660"), null);
});

// ── §10: 역순 응답·행 유지·문맥 격리·문구 ────────────────────────────────
test("§10: 역순 응답은 최신 상태를 덮지 못하고 오래된 대사 행도 지워지지 않는다", () => {
  const fresh = status({ server_time: "2026-12-11T09:00:30Z", operations: [operation({ revision: 4 })] });
  const stale = status({ server_time: "2026-12-11T09:00:10Z", operations: [operation({ revision: 2, status_label: "첫 관측" })] });
  assert.equal(reconcileStatusIsNewer(fresh, null), true);
  assert.equal(reconcileStatusIsNewer(stale, fresh), false, "구 revision 이 최신 revision 을 덮었다");
  assert.equal(reconcileStatusIsNewer(fresh, stale), true);
  // 같은 서버 시각이면 operation revision 으로 비교한다.
  const sameTimeOlder = status({ server_time: fresh.server_time, operations: [operation({ revision: 3 })] });
  assert.equal(reconcileStatusIsNewer(sameTimeOlder, fresh), false);

  // 오래된 행(수 시간 전)도 TTL 로 사라지지 않는다.
  const old = operation({ operation_id: "op_old", created_at: "2026-12-10T01:00:00Z" });
  const rows = deskReconcileRows([old], []);
  assert.equal(rows.length, 1);
  assert.equal(rows[0].operation_id, "op_old");
});

test("§10: 문맥 전환은 이전 시장·계좌 대사 행을 섞지 않고 합성 행은 수량 합계에 들어가지 않는다", () => {
  assert.notEqual(reconcileContextKey("kis", "prod", "kr"), reconcileContextKey("kis", "prod", "us"));
  const rows = deskReconcileRows([
    operation({ operation_id: "op_kr" }),
    operation({ operation_id: "op_us", symbol: "AAPL" }),
  ], [order()], { symbol: "AAPL" });
  assert.deepEqual(rows.map((row) => row.operation_id), ["op_us"]);

  const brokerOrders = [order(), order({ orderNo: "0000112", openQty: 3 })];
  const merged = mergeDeskOrdersWithReconcile(brokerOrders, [
    operation({ operation_id: "op_same", order_no: "0000111" }),
    operation({ operation_id: "op_extra" }),
  ]);
  // 같은 order_no 는 실제 주문 행과 병합되어 중복 표시하지 않는다.
  assert.deepEqual(merged.extras.map((row) => row.operation_id), ["op_extra"]);
  // 매도가능수량·미체결 합계는 브로커 주문 행만 센다.
  assert.equal(deskOpenQuantity(merged.orders), 13);
  assert.equal(merged.extras.every((row) => row.synthetic), true);
});

test("§10: 영문 내부 코드·HTTP 코드·trace ID·해시 라벨은 화면 문구로 옮기지 않는다", () => {
  assert.equal(safeReconcileLabel("result_indeterminate 502 trace abc123", "주문 결과 미확인"), "주문 결과 미확인");
  assert.equal(safeReconcileLabel("n18_stop_locked", "주문 결과 미확인"), "주문 결과 미확인");
  assert.equal(safeReconcileLabel("0123456789abcdef0123456789abcdef", "주문 결과 미확인"), "주문 결과 미확인");
  assert.equal(safeReconcileLabel("주문 결과 미확인", "—"), "주문 결과 미확인");
  const rows = deskReconcileRows([operation({ status_label: "result_indeterminate" })], []);
  const html = renderToStaticMarkup(createElement(DeskReconcileOperations, { rows, presentation: KR_PRESENTATION }));
  assert.doesNotMatch(html, /result_indeterminate|n18_/);
  assert.match(html, /주문 결과 미확인/);

  // 진행 표시는 고정 보조 위치 문구 하나뿐이다.
  assert.equal(reconcileQueryNote(status({ query_status: "running" })), "증권사 내역 확인 중");
  assert.equal(reconcileQueryNote(status()), null);
});

// ── 「주문 내역 확인」 순서·문맥 헤더·확인 후 잠금 경합 ──────────────────
test("§10: 주문 내역 확인은 대사 갱신 완료 뒤에 상태를 읽고 현재 문맥 헤더를 명시한다", async () => {
  const events: string[] = [];
  const headers = reconcileExecutionHeaders("ls", "prod");
  const ok = status({ server_time: "2026-12-11T09:00:20Z" });
  const refreshed = await runReconcileCheck("kr", { headers }, {
    refresh: async (_market, options) => { events.push(`refresh:${options?.headers["X-Execution-Broker"]}`); return {}; },
    status: async (_market, options) => { events.push(`status:${options?.headers["X-Execution-Broker"]}`); assert.deepEqual(options?.headers, headers); return ok; },
  });
  assert.deepEqual(events, ["refresh:ls", "status:ls"], "상태 조회가 대사 갱신보다 먼저 실행됐다");
  assert.equal(refreshed, ok);

  // 갱신 실패는 상태 조회를 막지 않지만, 상태 실패는 미확인(null)이다.
  const afterRefreshFailure = await runReconcileCheck("kr", { headers }, {
    refresh: async () => { throw new Error("fixture refresh failure"); },
    status: async () => ok,
  });
  assert.equal(afterRefreshFailure, ok);
  const afterStatusFailure = await runReconcileCheck("kr", { headers }, {
    refresh: async () => ({}),
    status: async () => { throw new Error("fixture status failure"); },
  });
  assert.equal(afterStatusFailure, null);
});

test("D1: 확인 모달 대기 중 도착한 서버 잠금은 전송 차단으로 판정된다", () => {
  const cleared = status();
  assert.equal(reconcileBlocksSend(cleared, "005930"), false);
  // 모달 대기 전에는 잠금이 없었지만 대기 중 새 상태가 도착한 경우(최신 ref) 차단.
  const arrived = status({
    server_time: "2026-12-11T09:00:40Z",
    symbol_locks: [{
      scope_key: "kis|prod|a1b2c3d4e5f60708|kr|005930",
      symbol: "005930",
      locked: true,
      resumable: false,
      generation: 1,
      status_label: "주문 결과 미확인",
      locked_at: baseline,
      unresolved_count: 1,
    }],
  });
  assert.equal(reconcileBlocksSend(cleared, "005930"), false);
  assert.equal(reconcileBlocksSend(arrived, "005930"), true);
  assert.equal(reconcileBlocksSend(arrived, "000660"), false);
  // 증권사 연결 정지는 종목과 무관하게 차단한다.
  const halted = status({ connection_halt: { halted: true, generation: 2, reason_label: "증거 손상", resumable: false, halted_at: baseline } });
  assert.equal(reconcileBlocksSend(halted, "000660"), true);
});
