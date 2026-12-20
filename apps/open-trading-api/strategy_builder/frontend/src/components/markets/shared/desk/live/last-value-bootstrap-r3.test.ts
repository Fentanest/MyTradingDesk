import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { decodeLastKnownPrices, type LastKnownPricesResponse } from "@/lib/api/market";
import {
  applyDisplayQuoteBootstrap,
  createQuoteOnlyStore,
  quoteBootstrapDue,
  quoteLookupErrorFor,
  type QuoteAxisContext,
} from "./useQuoteOnlyStream";

const KEY = "us:regular:open::AAPL,KO";
const CTX: QuoteAxisContext = { axis: "regular", state: "open", tradingDate: null };
const BASE = {
  source: "ls-last-known",
  market: "us" as const,
  quote_axis: "regular" as const,
};

function row(symbol: string, price: number | null, overrides: Record<string, unknown> = {}) {
  return {
    kind: "snapshot",
    market: "us",
    symbol,
    quote_axis: "regular",
    price,
    source: "feed_snapshot",
    price_date: "2026-12-18",
    quoted_at: "2026-12-18T20:59:58Z",
    observed_at: "2026-12-18T21:00:00Z",
    durable_at: "2026-12-18T21:00:00Z",
    stale_reason: "last_known_snapshot",
    ...overrides,
  };
}

function response(
  quotes: ReturnType<typeof row>[],
  extra: Record<string, unknown> = {},
  requested: string[] | undefined = ["AAPL", "KO"],
): LastKnownPricesResponse {
  return {
    ...BASE,
    quotes,
    ...(requested ? { requested_codes: requested } : {}),
    ...extra,
  } as LastKnownPricesResponse;
}

function freshStore() {
  const store = createQuoteOnlyStore();
  store.reset(KEY);
  return store;
}

test("R3-4 decoder accepts boolean per-quote query_failed and rejects non-boolean values", () => {
  const decoded = decodeLastKnownPrices({
    ...BASE,
    query_failed: true,
    quotes: [
      row("AAPL", 337.67, { query_failed: false }),
      row("KO", 120, { query_failed: true }),
    ],
  });
  assert.equal(decoded.query_failed, true);
  assert.equal(decoded.quotes[0].query_failed, false);
  assert.equal(decoded.quotes[1].query_failed, true);
  for (const invalid of ["false", 0, null]) {
    assert.throws(
      () => decodeLastKnownPrices({ ...BASE, quotes: [row("AAPL", 337.67, { query_failed: invalid })] }),
      /11필드/,
      `query_failed=${String(invalid)} must be rejected`,
    );
  }
});

test("R3-4 batch partial failure settles only explicitly successful AAPL and keeps KO failed", () => {
  const store = freshStore();
  // A prior whole-batch failure registered both symbols.
  applyDisplayQuoteBootstrap(store, response([row("AAPL", 337.67), row("KO", 120)], { query_failed: true }), "us", CTX, KEY);
  assert.deepEqual([...store.getSnapshot().errorCodes].sort(), ["AAPL", "KO"]);

  const decoded = decodeLastKnownPrices({
    ...BASE,
    query_failed: true,
    quotes: [
      row("AAPL", 337.67, { query_failed: false }),
      row("KO", 120, { query_failed: true }),
    ],
  });
  applyDisplayQuoteBootstrap(store, { ...decoded, requested_codes: ["AAPL", "KO"] }, "us", CTX, KEY);
  const snap = store.getSnapshot();
  assert.equal(quoteLookupErrorFor(snap, "AAPL"), null, "a confirmed successful row has no lookup failure notice");
  assert.match(quoteLookupErrorFor(snap, "KO") ?? "", /^시세 조회 실패/);
  assert.deepEqual([...snap.errorCodes], ["KO"]);
  assert.equal(snap.byCode.AAPL.price, 337.67);
  assert.equal(quoteBootstrapDue({ ...snap, lastFrameAt: 1000 }, 1000), true, "remaining failure keeps retrying");
});

test("R3-4 fail-closed: own row failure, missing row flags, and HTTP 502 keep AAPL failed", () => {
  // AAPL itself failed; KO succeeded.
  {
    const store = freshStore();
    applyDisplayQuoteBootstrap(
      store,
      response([
        row("AAPL", 337.67, { query_failed: true }),
        row("KO", 120, { query_failed: false }),
      ], { query_failed: true }),
      "us", CTX, KEY,
    );
    const snap = store.getSnapshot();
    assert.match(quoteLookupErrorFor(snap, "AAPL") ?? "", /^시세 조회 실패/);
    assert.equal(quoteLookupErrorFor(snap, "KO"), null);
    assert.deepEqual([...snap.errorCodes], ["AAPL"]);
    assert.equal(quoteBootstrapDue({ ...snap, lastFrameAt: 1000 }, 1000), true);
  }
  // Old/whole-failure payload: no per-row flags, top-level query_failed true.
  {
    const store = freshStore();
    applyDisplayQuoteBootstrap(
      store,
      response([row("AAPL", 337.67), row("KO", 120)], { query_failed: true }),
      "us", CTX, KEY,
    );
    const snap = store.getSnapshot();
    assert.match(quoteLookupErrorFor(snap, "AAPL") ?? "", /^시세 조회 실패/);
    assert.match(quoteLookupErrorFor(snap, "KO") ?? "", /^시세 조회 실패/);
    assert.deepEqual([...snap.errorCodes].sort(), ["AAPL", "KO"]);
  }
  // HTTP 502 error response ignores per-row false proof.
  {
    const store = freshStore();
    applyDisplayQuoteBootstrap(
      store,
      response([row("AAPL", 337.67, { query_failed: false })], {
        query_failed: true,
        status: "error",
      }, ["AAPL"]),
      "us", CTX, KEY,
    );
    const snap = store.getSnapshot();
    assert.match(quoteLookupErrorFor(snap, "AAPL") ?? "", /^시세 조회 실패/);
    assert.deepEqual([...snap.errorCodes], ["AAPL"]);
    assert.equal(quoteBootstrapDue({ ...snap, lastFrameAt: 1000 }, 1000), true);
  }
});

test("R3-4 fail-closed: top-level false still fails any row marked query_failed true", () => {
  // Explicit row failure in scope never settles; KO still settles.
  {
    const store = freshStore();
    applyDisplayQuoteBootstrap(
      store,
      response([
        row("AAPL", 337.67, { query_failed: true }),
        row("KO", 120, { query_failed: false }),
      ], { query_failed: false }),
      "us", CTX, KEY,
    );
    const snap = store.getSnapshot();
    assert.match(quoteLookupErrorFor(snap, "AAPL") ?? "", /^시세 조회 실패/);
    assert.equal(quoteLookupErrorFor(snap, "KO"), null);
    assert.deepEqual([...snap.errorCodes], ["AAPL"]);
    assert.equal(quoteBootstrapDue({ ...snap, lastFrameAt: 1000 }, 1000), true);
  }
  // Price-less failed row (absent from snapshots) is still registered fail-closed.
  {
    const store = freshStore();
    applyDisplayQuoteBootstrap(
      store,
      response([
        row("AAPL", null, { query_failed: true }),
        row("KO", 120, { query_failed: false }),
      ], { query_failed: false }, undefined),
      "us", CTX, KEY,
    );
    const snap = store.getSnapshot();
    assert.match(quoteLookupErrorFor(snap, "AAPL") ?? "", /^시세 조회/);
    assert.equal(quoteLookupErrorFor(snap, "KO"), null);
    assert.deepEqual([...snap.errorCodes], ["AAPL"]);
    assert.equal(snap.byCode.KO.price, 120);
    assert.equal(quoteBootstrapDue({ ...snap, lastFrameAt: 1000 }, 1000), true);
  }
});
