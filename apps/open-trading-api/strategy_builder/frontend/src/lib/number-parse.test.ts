import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { toFiniteNumber, toNumber } from "./number-parse";

test("number-parse 는 콤마·공백·빈 값 규약을 보존한다", () => {
  assert.equal(toFiniteNumber("1,234.5"), 1234.5);
  assert.equal(toFiniteNumber(" 1,234 "), 1234);
  assert.equal(toFiniteNumber("1 234", { stripWhitespace: true }), 1234);
  assert.equal(toFiniteNumber("1 234"), null);
  assert.equal(toFiniteNumber(""), null);
  assert.equal(toFiniteNumber("-"), null);
  assert.equal(toFiniteNumber(null), null);
  assert.equal(toFiniteNumber(Number.NaN), null);
  assert.equal(toNumber("", 0), 0);
  assert.equal(toNumber("2,500", 0), 2500);
  assert.equal(toNumber("nope", -1), -1);
});
