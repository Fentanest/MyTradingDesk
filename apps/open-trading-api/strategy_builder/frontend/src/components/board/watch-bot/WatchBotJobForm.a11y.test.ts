import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

test("D574-P3-2 1단계 전략/캔들 기준 select 는 id 와 aria-label 을 가진다", () => {
  const source = readFileSync(new URL("./WatchBotJobForm.tsx", import.meta.url), "utf8");
  assert.match(source, /id="watchbot-strategy-select"[\s\S]*?aria-label="전략"/);
  assert.match(source, /id="watchbot-timeframe-select"[\s\S]*?aria-label="전략 캔들 기준"/);
  assert.match(source, /@\/generated\/frontend-shared\/strategy\/strategy-timeframes/);
  assert.doesNotMatch(source, /@\/lib\/markets\/strategy-timeframes/);
});
