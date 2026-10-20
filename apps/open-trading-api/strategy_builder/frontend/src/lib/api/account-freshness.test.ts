import assert from "node:assert/strict";
import test from "node:test";
import { clearSharedExecutionReads } from "./client";
import { getOrdersAccount, getPendingOrders, getOrderHistory } from "./orders";

test("stale empty account is a failed refresh, while a fresh empty account is valid", async () => {
  const originalFetch = globalThis.fetch;
  const account = { deposit: { deposit: 0, total_eval: 0, purchase_amount: 0, eval_amount: 0, profit_loss: 0 }, holdings: [], holdings_count: 0 };
  try {
    globalThis.fetch = async () => Response.json({ status: "success", stale: true, stale_reason: "fixture upstream failure", data: account });
    clearSharedExecutionReads();
    await assert.rejects(getOrdersAccount(), /계좌 최신 조회 실패/);
    globalThis.fetch = async () => Response.json({ status: "success", data: account });
    clearSharedExecutionReads();
    assert.deepEqual(await getOrdersAccount(), account);
  } finally {
    globalThis.fetch = originalFetch;
    clearSharedExecutionReads();
  }
});

for (const [label, load] of [["미체결", getPendingOrders], ["이력", getOrderHistory]] as const) {
  test(`${label}: stale empty orders cannot establish a current zero count`, async () => {
    const originalFetch = globalThis.fetch;
    const data = { orders: [], total_count: 0 };
    try {
      globalThis.fetch = async () => Response.json({ status: "success", stale: true, stale_reason: "fixture upstream failure", data });
      clearSharedExecutionReads();
      await assert.rejects(load(), /최신 조회 실패/);
      globalThis.fetch = async () => Response.json({ status: "success", data });
      clearSharedExecutionReads();
      assert.deepEqual((await load()).data, data);
    } finally {
      globalThis.fetch = originalFetch;
      clearSharedExecutionReads();
    }
  });
}
