import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { deleteImportedStrategy } from "./import-actions";
import type { StoredStrategy } from "@/types/builder";

const item = { id: "custom_1", name: "테스트 전략" };
const remaining: StoredStrategy[] = [];

test("R4-P2-4 삭제 확인을 취소하면 삭제·재조회를 호출하지 않는다", async () => {
  const calls: string[] = [];
  const result = await deleteImportedStrategy(item, {
    confirm: message => { calls.push(`confirm:${message}`); return false; },
    deleteStrategy: async id => { calls.push(`delete:${id}`); return true; },
    loadConfirmedStrategies: async () => { calls.push("reload"); return remaining; },
  });
  assert.deepEqual(result, { status: "cancelled" });
  assert.equal(calls.length, 1);
  assert.match(calls[0], /테스트 전략.*삭제할까요/);
});

test("R4-P2-4 삭제 확인 후 삭제하고 서버 권위 목록을 다시 읽는다", async () => {
  const calls: string[] = [];
  const result = await deleteImportedStrategy(item, {
    confirm: message => { calls.push(`confirm:${message}`); return true; },
    deleteStrategy: async id => { calls.push(`delete:${id}`); return true; },
    loadConfirmedStrategies: async () => { calls.push("reload"); return remaining; },
  });
  assert.deepEqual(calls, [
    "confirm:'테스트 전략' 전략을 삭제할까요? 삭제한 전략은 되돌릴 수 없습니다.",
    "delete:custom_1",
    "reload",
  ]);
  assert.deepEqual(result, { status: "deleted", items: remaining, notice: "'테스트 전략' 전략을 삭제했습니다." });
});

test("R4-P2-4 삭제 실패·재조회 실패는 오류로 보고한다", async () => {
  const missing = await deleteImportedStrategy(item, {
    confirm: () => true,
    deleteStrategy: async () => false,
    loadConfirmedStrategies: async () => [],
  });
  assert.equal(missing.status, "failed");
  if (missing.status === "failed") assert.match(missing.message, /다시 확인/);

  const failed = await deleteImportedStrategy(item, {
    confirm: () => true,
    deleteStrategy: async () => true,
    loadConfirmedStrategies: async () => { throw new Error("offline"); },
  });
  assert.equal(failed.status, "failed");
  if (failed.status === "failed") assert.match(failed.message, /삭제하지 못했습니다/);
});
