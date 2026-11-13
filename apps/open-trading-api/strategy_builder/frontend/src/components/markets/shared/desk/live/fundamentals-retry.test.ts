import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { retryUnavailableFundamentals } from "./fundamentals-retry";

test("성공 응답의 fundamentals unavailable도 400/800ms backoff 뒤 재조회한다", async () => {
  const calls: number[] = [];
  const waits: number[] = [];
  const response = await retryUnavailableFundamentals(
    async (attempt) => {
      calls.push(attempt);
      return {
        status: "success",
        data: { fundamentals_unavailable: attempt < 2, per: attempt === 2 ? 12.34 : undefined },
      };
    },
    {
      wait: async (delay) => {
        waits.push(delay);
      },
    },
  );

  assert.deepEqual(calls, [0, 1, 2]);
  assert.deepEqual(waits, [400, 800]);
  assert.equal(response.data.per, 12.34);
  assert.equal(response.data.fundamentals_unavailable, false);
});

test("마지막 unavailable 응답과 사유를 숨기지 않는다", async () => {
  const response = await retryUnavailableFundamentals(
    async () => ({
      status: "success",
      data: { fundamentals_unavailable: true, fundamentals_unavailable_reason: "LS blocked" },
    }),
    { delays: [0], wait: async () => undefined },
  );

  assert.equal(response.data.fundamentals_unavailable, true);
  assert.equal(response.data.fundamentals_unavailable_reason, "LS blocked");
});
