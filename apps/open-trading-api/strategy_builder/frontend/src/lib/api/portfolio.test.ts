/**
 * Portfolio client boundary tests.
 *
 * U2 conclusion: every page GET is credential-free while capture alone keeps
 * the operator bearer in headers. A nullable callback capture was
 * rejected because TypeScript cannot prove that fetch executes before access;
 * an append-only call list preserves the same runtime assertion and type-checks.
 */

import assert from "node:assert/strict";
import test from "node:test";

import {
  capturePortfolioSnapshots,
  getPortfolioOverview,
  getPortfolioPerformance,
  getPortfolioPublicPerformance,
  getPortfolioSnapshots,
} from "./portfolio";

test("public portfolio performance is fetched immediately without credentials", async (t) => {
  const originalFetch = globalThis.fetch;
  const captured: Array<{ url: URL; headers: Headers }> = [];
  t.after(() => { globalThis.fetch = originalFetch; });
  globalThis.fetch = async (input, init) => {
    captured.push({ url: new URL(String(input)), headers: new Headers(init?.headers) });
    return new Response(JSON.stringify({
      schema_version: 1,
      as_of_date: "2026-09-02",
      status: "available",
      curve: [
        { date: "2026-09-01", cumulative_return_pct: 0 },
        { date: "2026-09-02", cumulative_return_pct: 1.25 },
      ],
      period_returns_pct: { one_day: 1.25, one_month: null, ytd: null, all: 1.25 },
    }), { status: 200, headers: { "content-type": "application/json" } });
  };

  const result = await getPortfolioPublicPerformance();
  assert.equal(result.curve.at(-1)?.cumulative_return_pct, 1.25);
  assert.equal(captured[0]?.url.pathname, "/api/portfolio/public-performance");
  assert.equal(captured[0]?.headers.get("authorization"), null);
});

test("three page GETs are credential-free and capture alone binds operator challenge", async (t) => {
  const originalFetch = globalThis.fetch;
  const captured: Array<{ url: URL; headers: Headers; body: Record<string, unknown> }> = [];
  t.after(() => { globalThis.fetch = originalFetch; });
  globalThis.fetch = async (input, init) => {
    const url = new URL(String(input));
    captured.push({
      url,
      headers: new Headers(init?.headers),
      body: JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>,
    });
    const data = !url.pathname.endsWith("/capture")
      ? { schema_version: 2, as_of: "2026-09-02T00:00:00Z", next_refresh_at: "2026-09-02T00:00:30Z", stale: false, holdings: [], valuations: [], twr: [], period_returns_pct: { one_day: null, one_month: null, ytd: null, all: null }, broker_errors: [] }
      : { plan: { logical_date: "2026-09-02", cutoff: "2026-09-02T16:00:00-04:00", eligible: true, status: "final" }, snapshots: [], errors: [], request_id: "op-fixture", deduplicated: false };
    return new Response(JSON.stringify({ status: "success", data }), {
      status: 200,
      headers: { "content-type": "application/json" },
    });
  };

  await getPortfolioSnapshots();
  await getPortfolioOverview();
  await getPortfolioPerformance();
  await capturePortfolioSnapshots("memory-only-token", "portfolio-test-001", "challenge-1");

  assert.deepEqual(captured.map((item) => item.url.pathname), [
    "/api/portfolio/snapshots",
    "/api/portfolio/overview",
    "/api/portfolio/performance",
    "/api/portfolio/snapshots/capture",
  ]);
  assert.ok(captured.slice(0, 3).every((item) => item.headers.get("authorization") === null));
  assert.equal(captured[3]?.headers.get("authorization"), "Bearer memory-only-token");
  assert.deepEqual(captured[3]?.body, {
    idempotency_key: "portfolio-test-001",
    challenge_id: "challenge-1",
  });
  assert.ok(captured.every((item) => !item.url.toString().includes("memory-only-token")));
});
