import assert from "node:assert/strict";
import test from "node:test";

import {
  aftermarketSupportMessage,
  decodeAftermarketSupport,
} from "./aftermarket-support";

const base = {
  schema_version: 1,
  scope: "krx_aftermarket_extension",
  fact_revision: "n18-broker-facts-20260919",
  effective_from: "20260914",
} as const;

test("n18-a1f decodes the pre-effective and effective unavailable states", () => {
  assert.deepEqual(decodeAftermarketSupport({
    ...base,
    trading_date: "20260913",
    state: "not_effective",
    reason: "before_effective_date",
  }), {
    ...base,
    trading_date: "20260913",
    state: "not_effective",
    reason: "before_effective_date",
  });
  assert.deepEqual(decodeAftermarketSupport({
    ...base,
    trading_date: "20260914",
    state: "unavailable",
    reason: "contracts_pending",
  }), {
    ...base,
    trading_date: "20260914",
    state: "unavailable",
    reason: "contracts_pending",
  });
});

test("n18-a1f treats absent or invalid sidecars as unsupported", () => {
  assert.equal(decodeAftermarketSupport(undefined), null);
  assert.equal(decodeAftermarketSupport({ ...base, trading_date: "20260230", state: "unavailable", reason: "contracts_pending" }), null);
  assert.equal(decodeAftermarketSupport({ ...base, schema_version: 2, trading_date: "20260914", state: "unavailable", reason: "contracts_pending" }), null);
  assert.equal(decodeAftermarketSupport({ ...base, trading_date: "20260914", state: "not_effective", reason: "before_effective_date" }), null);
  assert.equal(decodeAftermarketSupport({ ...base, trading_date: "20260913", state: "unavailable", reason: "contracts_pending" }), null);
  assert.equal(decodeAftermarketSupport({ ...base, trading_date: "20260914", state: "available", reason: "contracts_pending" }), null);
});

test("n18-a1f exposes the exact warning only on KRX-bearing axes", () => {
  const unsupported = decodeAftermarketSupport({
    ...base,
    trading_date: "20260914",
    state: "unavailable",
    reason: "contracts_pending",
  });
  assert.equal(aftermarketSupportMessage("J", unsupported), "한국거래소 장후 시간외 자료 상태 미확인");
  assert.equal(aftermarketSupportMessage("J", decodeAftermarketSupport({ ...base, trading_date: "20260914", state: "unavailable", reason: "calendar_unverified" })), "한국거래소 장후 시간외 자료 상태 미확인");
  assert.equal(aftermarketSupportMessage("UN", null), "한국거래소 장후 시간외 자료 상태 미확인");
  assert.equal(aftermarketSupportMessage("NX", unsupported), null);
  assert.equal(aftermarketSupportMessage("J", decodeAftermarketSupport({
    ...base,
    trading_date: "20260913",
    state: "not_effective",
    reason: "before_effective_date",
  })), null);
});

test("gateway available/applied turns the notice off and data_unavailable keeps the fact", () => {
  const applied = decodeAftermarketSupport({ ...base, trading_date: "20260915", state: "available", reason: "applied" });
  assert.notEqual(applied, null);
  assert.equal(aftermarketSupportMessage("J", applied), null);
  const missing = decodeAftermarketSupport({ ...base, trading_date: "20260915", state: "unavailable", reason: "data_unavailable" });
  assert.notEqual(missing, null);
  assert.equal(aftermarketSupportMessage("UN", missing), "한국거래소 장후 시간외 자료 없음");
  assert.equal(decodeAftermarketSupport({ ...base, trading_date: "20260913", state: "available", reason: "applied" }), null);
  assert.equal(decodeAftermarketSupport({ ...base, trading_date: null, state: "available", reason: "applied" }), null);
});

test("n18-a1f validates calendar dates without the process timezone", () => {
  assert.notEqual(decodeAftermarketSupport({ ...base, trading_date: "20280229", state: "unavailable", reason: "contracts_pending" }), null);
  assert.equal(decodeAftermarketSupport({ ...base, trading_date: "20270229", state: "unavailable", reason: "contracts_pending" }), null);
});
