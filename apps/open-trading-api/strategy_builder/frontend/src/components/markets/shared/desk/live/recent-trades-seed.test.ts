import assert from "node:assert/strict";
import test from "node:test";

import { createTapeReducer } from "./stream";

const row = (tradeTime: string, price: number, qty: number) => ({ price, qty, tradeTime });
const view = (t: ReturnType<typeof createTapeReducer>) => t.rows().map((r) => `${r.t} ${r.px}x${r.qty}`);

test("초기 목록은 받은 체결 시각 그대로 최신→과거로 보인다", () => {
  const tape = createTapeReducer();
  tape.seed([row("10:00:02", 101, 3), row("10:00:01", 100, 2)]);
  assert.deepEqual(view(tape), ["10:00:02 101x3", "10:00:01 100x2"]);
});

test("초기 목록이 실시간보다 늦게 와도 새 체결을 덮지 않고, 경계 시각 중복은 초기 목록 몫만 제거한다", () => {
  const tape = createTapeReducer();
  // seed 전에 이미 받은 실시간: 10:00:02 (seed 에도 있음), 같은 초 다른 체결, 이후 체결, seed 보다 이른 체결.
  tape.push(row("10:00:00", 99, 1));
  tape.push(row("10:00:02", 101, 3));
  tape.push(row("10:00:02", 101, 4));
  tape.push(row("10:00:03", 102, 5));
  tape.seed([row("10:00:02", 101, 3), row("10:00:01", 100, 2)]);
  assert.deepEqual(view(tape), ["10:00:03 102x5", "10:00:02 101x4", "10:00:02 101x3", "10:00:01 100x2"]);
});

test("seed 뒤 실시간: 초기 목록에 있던 체결의 지연 도착은 버리고 같은 초의 새 체결·이후 체결은 모두 추가한다", () => {
  const tape = createTapeReducer();
  tape.seed([row("10:00:02", 101, 3), row("10:00:01", 100, 2)]);
  tape.push(row("10:00:02", 101, 3)); // seed 에 이미 있음(지연 도착)
  tape.push(row("10:00:02", 101, 3)); // 같은 초·같은 가격·수량의 두 번째 체결 — 초기 목록 몫을 넘으므로 추가
  tape.push(row("10:00:01", 100, 2)); // seed 보다 이른 시각 — 이미 목록에 있다
  tape.push(row("10:00:04", 99, 1));
  assert.deepEqual(view(tape), ["10:00:04 99x1", "10:00:02 101x3", "10:00:02 101x3", "10:00:01 100x2"]);
});

test("방향은 초기 목록부터 이어서 업틱 규칙으로 추정한다", () => {
  const tape = createTapeReducer();
  tape.seed([row("10:00:02", 99, 1), row("10:00:01", 100, 1)]);
  tape.push(row("10:00:03", 101, 1));
  assert.deepEqual(tape.rows().map((r) => r.side), ["매수", "매도", "매수"]);
});

test("빈 초기 목록은 이미 받은 실시간 체결을 건드리지 않는다", () => {
  const tape = createTapeReducer();
  tape.push(row("10:00:00", 99, 1));
  tape.seed([]);
  assert.deepEqual(view(tape), ["10:00:00 99x1"]);
});
