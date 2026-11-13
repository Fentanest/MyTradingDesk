import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { krDeskLiveAdapter } from "./kr";

for (const failure of ["network_error", "503", "present_false"]) {
  test(`U10 off preserves orderbook failure: ${failure}`, async () => {
    const original = globalThis.fetch;
    globalThis.fetch = async (input) => {
      const path = String(input);
      if (path.includes("/orderbook?")) {
        if (failure === "network_error") throw new Error("offline fixture");
        if (failure === "503") return new Response("unavailable", { status: 503 });
        return Response.json({ orderbooks: [{ stock_code: "005930", present: false }] });
      }
      if (path.includes("/auction-indication?")) return Response.json({ capabilities: [], items: [] });
      if (path.includes("/prices?")) return Response.json({ quotes: [] });
      throw new Error(`Unexpected request ${path}`);
    };
    try {
      const ctx = { code: "005930", session: "J" as const, timeframe: "D" };
      const auction = krDeskLiveAdapter.fetchAuction!(ctx);
      await assert.rejects(krDeskLiveAdapter.fetchOrderbook(ctx), /offline fixture|unavailable|호가 자료 없음/);
      assert.deepEqual(await auction, { overlay: { auction: null } });
    } finally { globalThis.fetch = original; }
  });
}

test("U10 indication poll patch never owns the ladder or orderbook status", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async () => Response.json({ capabilities: ["auction_indication_v1"], items: [{
    schema_version: 1, symbol: "005930", venue: "krx", state: "pending", phase: "opening_auction",
    activation_id: "fixture:1", expected_price: null, expected_volume: null,
  }] });
  try {
    const patch = await krDeskLiveAdapter.fetchAuction!({ code: "005930", session: "J", timeframe: "D" });
    assert.deepEqual(Object.keys(patch.overlay), ["auction"]);
    assert.equal(patch.overlay.auction?.state, "pending");
  } finally { globalThis.fetch = original; }
});
