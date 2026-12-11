import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import {
  buildAdminCloseBody,
  buildAdminResumeBody,
  connectionHaltKey,
  emptyCloseForm,
  groupAdminReconcile,
  operationStatusText,
  RECONCILE_ASSERTIONS,
  type ReconcileCloseForm,
} from "./OrderReconcilePanel";
import {
  closeOrderReconcileOperation,
  getAdminOrderReconcileOperations,
  getOrderReconcileStatus,
  refreshOrderReconcile,
  resumeOrderReconcile,
  runAdminOrderReconcile,
  type AdminOrderReconcileResponse,
  type ReconcileOperationDTO,
} from "@/lib/api/order-reconcile";

const sha = "a".repeat(64);

function form(patch: Partial<ReconcileCloseForm> = {}): ReconcileCloseForm {
  return {
    ...emptyCloseForm(),
    evidence_ref: "gateway:orders/2026-12-11/0001",
    evidence_sha256: sha,
    reason: "원문 확인",
    ...patch,
  };
}

function operation(patch: Partial<ReconcileOperationDTO> = {}): ReconcileOperationDTO {
  return {
    operation_id: "op_1",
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
    created_at: "2026-12-11T09:00:00Z",
    last_query_at: null,
    last_success_at: null,
    revision: 1,
    ...patch,
  };
}

test("D3: 네 종결 단언은 필요한 값만 서버 계약 본문으로 보낸다", () => {
  assert.equal(RECONCILE_ASSERTIONS.length, 4);

  const found = buildAdminCloseBody(form({ assertion: "order_found_with_number", order_no: "0000111", quantity: "10" }));
  assert.deepEqual(found.body, {
    assertion: "order_found_with_number",
    evidence_ref: "gateway:orders/2026-12-11/0001",
    evidence_sha256: sha,
    reason: "원문 확인",
    order_no: "0000111",
    quantity: "10",
  });
  assert.equal(buildAdminCloseBody(form({ assertion: "order_found_with_number", order_no: "0000111" })).error !== undefined, true);

  // 주문 없음 확인 — 번호/수량을 만들지 않는다.
  const missing = buildAdminCloseBody(form({ assertion: "no_such_order_confirmed", order_no: "0000111", quantity: "10", filled: "3" }));
  assert.deepEqual(Object.keys(missing.body ?? {}).sort(), ["assertion", "evidence_ref", "evidence_sha256", "reason"].sort());
  assert.equal("order_no" in (missing.body ?? {}), false);
  assert.equal("quantity" in (missing.body ?? {}), false);
  assert.equal("filled" in (missing.body ?? {}), false);

  const cancelled = buildAdminCloseBody(form({ assertion: "cancel_confirmed", order_no: "0000111", quantity: "5", filled: "0" }));
  assert.equal(cancelled.body?.quantity, "5");
  assert.equal(cancelled.body?.filled, "0");
  assert.equal(buildAdminCloseBody(form({ assertion: "cancel_confirmed", order_no: "0000111", quantity: "5" })).error !== undefined, true);

  const filled = buildAdminCloseBody(form({ assertion: "filled_qty_confirmed", order_no: "0000111", quantity: "4" }));
  assert.equal(filled.body?.quantity, "4");
  assert.equal("filled" in (filled.body ?? {}), false);
  assert.equal(buildAdminCloseBody(form({ assertion: "filled_qty_confirmed", order_no: "0000111", quantity: "0" })).error !== undefined, true);

  // 브라우저가 임의 verified 필드를 만들지 않는다.
  for (const assertion of ["order_found_with_number", "no_such_order_confirmed", "cancel_confirmed", "filled_qty_confirmed"] as const) {
    const built = buildAdminCloseBody(form({ assertion, order_no: "0000111", quantity: "1", filled: "1" }));
    assert.ok(built.body);
    assert.equal("verified" in built.body!, false);
  }

  assert.equal(buildAdminCloseBody(form({ evidence_sha256: "not-a-hash" })).error, "근거 SHA-256 64자리를 입력해 주세요");
  assert.equal(buildAdminCloseBody(form({ reason: "  " })).error, "관리자 사유를 입력해 주세요");
});

test("D1: 명시 재개는 서버가 준 정확한 generation 과 관리자 사유를 보낸다", () => {  const symbol = buildAdminResumeBody({
    target: "symbol_lock",
    scope_key: "kis|prod|a1b2c3d4e5f60708|kr|005930",
    connection_key: "",
    generation: 7,
    reason: "증권사 앱에서 결과 확인",
  });
  assert.deepEqual(symbol.body, {
    target: "symbol_lock",
    scope_key: "kis|prod|a1b2c3d4e5f60708|kr|005930",
    generation: 7,
    reason: "증권사 앱에서 결과 확인",
  });
  const halt = buildAdminResumeBody({
    target: "connection_halt",
    scope_key: "",
    connection_key: "kis|prod",
    generation: 3,
    reason: "증거 저장소 복구 확인",
  });
  assert.deepEqual(halt.body, {
    target: "connection_halt",
    connection_key: "kis|prod",
    generation: 3,
    reason: "증거 저장소 복구 확인",
  });
  assert.equal(buildAdminResumeBody({ target: "symbol_lock", scope_key: "", connection_key: "", generation: 1, reason: "x" }).error !== undefined, true);
  assert.equal(buildAdminResumeBody({ target: "symbol_lock", scope_key: "k", connection_key: "", generation: 1, reason: " " }).error, "관리자 재개 사유를 입력해 주세요");
});

test("D2: 연결 재개는 행의 connection_key/provider·profile만 쓰고 상단 입력으로 추측하지 않는다", () => {
  assert.equal(connectionHaltKey({ halted: true, generation: 2, reason_label: null, resumable: true, halted_at: null, connection_key: "ls|prod" }), "ls|prod");
  assert.equal(connectionHaltKey({ halted: true, generation: 2, reason_label: null, resumable: true, halted_at: null, connection_key: "  ", provider: "toss", profile: "prod" }), "toss|prod");
  assert.equal(connectionHaltKey({ halted: true, generation: 2, reason_label: null, resumable: true, halted_at: null }), "");
  // 키가 없으면 재개 본문을 만들지 않는다(비활성 근거).
  assert.equal(buildAdminResumeBody({ target: "connection_halt", scope_key: "", connection_key: connectionHaltKey({ halted: true, generation: 2, reason_label: null, resumable: true, halted_at: null }), generation: 2, reason: "확인" }).error !== undefined, true);
});

test("관리자 목록은 연결 정지·종목 잠금·미해소·확정·종결·모순을 분리한다", () => {
  const payload: AdminOrderReconcileResponse = {
    server_time: "2026-12-11T09:00:00Z",
    connection_halts: [{ halted: true, generation: 2, reason_label: "증거 손상", resumable: true, halted_at: null }],
    symbol_locks: [{ scope_key: "k", symbol: "005930", locked: true, resumable: false, generation: 1, status_label: "주문 결과 미확인", locked_at: null, unresolved_count: 1 }],
    operations: [
      { ...operation({ operation_id: "u" }), provider: "kis", profile: "prod" },
      { ...operation({ operation_id: "r", resumable: true, status_label: "확정 · 재개 가능" }), provider: "kis", profile: "prod" },
      { ...operation({ operation_id: "c", operator_closed: true }), provider: "kis", profile: "prod" },
      { ...operation({ operation_id: "x", reconcile_status: "contradiction" }), provider: "kis", profile: "prod" },
    ],
  };
  const groups = groupAdminReconcile(payload);
  assert.equal(groups.connectionHalts.length, 1);
  assert.equal(groups.symbolLocks.length, 1);
  assert.deepEqual(groups.unresolved.map((op) => op.operation_id), ["u"]);
  assert.deepEqual(groups.resumable.map((op) => op.operation_id), ["r"]);
  assert.deepEqual(groups.operatorClosed.map((op) => op.operation_id), ["c"]);
  assert.deepEqual(groups.contradiction.map((op) => op.operation_id), ["x"]);
  assert.match(operationStatusText(payload.operations[0]), /주문 결과 미확인/);
});

test("공용 대사 API 는 고정 경로·메서드로 호출한다", async (t) => {
  const calls: { path: string; method: string; headers: HeadersInit | undefined }[] = [];
  t.mock.method(globalThis, "fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ path: new URL(String(input)).pathname + new URL(String(input)).search, method: init?.method ?? "GET", headers: init?.headers });
    return Response.json({ status: "success", server_time: "2026-12-11T09:00:00Z", market: "kr", connection_halt: { halted: false }, symbol_locks: [], operations: [] });
  });
  await getOrderReconcileStatus("kr");
  await refreshOrderReconcile("us");
  await getAdminOrderReconcileOperations({ market: "kr", status: "unresolved" });
  await runAdminOrderReconcile({ provider: "kis", profile: "prod", market: "kr" });
  await closeOrderReconcileOperation("op_1", { assertion: "no_such_order_confirmed", evidence_ref: "op:1", evidence_sha256: sha, reason: "확인" });
  await resumeOrderReconcile({ target: "symbol_lock", scope_key: "k", generation: 1, reason: "확인" });

  assert.deepEqual(calls.map((call) => `${call.method} ${call.path}`), [
    "GET /api/orders/reconcile/status?market=kr",
    "POST /api/orders/reconcile/refresh?market=us",
    "GET /api/system/ops/order-reconcile/operations?market=kr&status=unresolved",
    "POST /api/system/ops/order-reconcile/run",
    "POST /api/system/ops/order-reconcile/operations/op_1/close",
    "POST /api/system/ops/order-reconcile/resume",
  ]);
  const headers = new Headers(calls[0].headers);
  assert.ok(headers.get("X-Execution-Broker"));
  assert.equal(headers.get("X-Execution-Profile"), "prod");
});
