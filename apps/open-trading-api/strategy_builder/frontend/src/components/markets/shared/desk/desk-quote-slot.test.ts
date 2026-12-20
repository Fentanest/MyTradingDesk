import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { composeDeskQuoteSlot } from "./useDeskController";

test("R4-P2-2 quote 슬롯은 bootstrap 중에도 표시 가격이 있으면 pending을 벗어난다", () => {
  const failed = { phase: "failed" as const, reason: "시세 조회 실패" };
  const slot = composeDeskQuoteSlot({
    closePending: false, quoteBootstrapping: true, livePrice: 201_500, base: failed,
  });
  assert.notEqual(slot.phase, "pending");
  assert.equal(slot.phase, "failed");
});

test("R4-P2-2 quote 슬롯은 bootstrap 종료 후 실제 상태(실패/빈/라이브)로 pending에서 벗어난다", () => {
  const pending = composeDeskQuoteSlot({
    closePending: false, quoteBootstrapping: true, livePrice: null,
    base: { phase: "pending", reason: "조회 중" },
  });
  assert.equal(pending.phase, "pending");
  for (const base of [
    { phase: "failed" as const, reason: "호가 없음" },
    { phase: "empty" as const, reason: "자료 없음" },
    { phase: "live" as const, reason: "시세 미수신" },
  ]) {
    const slot = composeDeskQuoteSlot({
      closePending: false, quoteBootstrapping: false, livePrice: null, base,
    });
    assert.equal(slot.phase, base.phase);
  }
});

test("R4-P2-2 quote 슬롯 이유 문구는 중복 없이 합쳐진다", () => {
  const slot = composeDeskQuoteSlot({
    closePending: false, quoteBootstrapping: false, livePrice: null,
    base: { phase: "live", reason: "일봉 종가" },
    quoteNotice: "시세 조회 실패", sparkNote: "시세 조회 실패",
  });
  assert.equal(slot.phase, "live");
  assert.equal(slot.reason, "일봉 종가 · 시세 조회 실패");
});
