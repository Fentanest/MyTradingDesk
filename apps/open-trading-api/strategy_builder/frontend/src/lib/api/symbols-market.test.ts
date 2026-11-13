import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { normalizeWatchlistEntry } from "../watchlist-normalize";
import { getSymbolByCode } from "./symbols";

test("시장을 모르는 국내 종목은 코스피로 짐작하지 않고 미확인(null)으로 둔다", async () => {
  const unknown = normalizeWatchlistEntry({ code: "247540", name: "에코프로비엠", exchange: null, exchange_name: "" });
  assert.equal(unknown.exchange, null);
  assert.equal(unknown.exchange_name, "");
  const kosdaq = normalizeWatchlistEntry({ code: "247540", name: "x", exchange: "kosdaq", exchange_name: "" });
  assert.deepEqual([kosdaq.exchange, kosdaq.exchange_name], ["kosdaq", "KOSDAQ"]);

  const original = globalThis.fetch;
  globalThis.fetch = (async () =>
    new Response(JSON.stringify({ data: { code: "247540", name: "에코프로비엠" } }), {
      status: 200,
      headers: { "content-type": "application/json" },
    })) as typeof fetch;
  try {
    const symbol = await getSymbolByCode("247540");
    assert.equal(symbol?.exchange, null);
    assert.equal(symbol?.exchange_name, "");
  } finally {
    globalThis.fetch = original;
  }
});
