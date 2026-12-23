import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { normalizeSymbol } from "./symbol-normalize";

test("normalizeSymbol 은 trim + 대문자로 정규화한다", () => {
  assert.equal(normalizeSymbol(" aapl "), "AAPL");
  assert.equal(normalizeSymbol("005930"), "005930");
  assert.equal(normalizeSymbol(""), "");
});
