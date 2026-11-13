import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { enterTapeContext, tapeNoteOf, withTapeNote, type TapeNote, type TapeNotes } from "./recent-trades";
import { createTapeReducer } from "./stream";

const row = (tradeTime: string, price: number, qty: number, tradingDate: string | null = null) => ({ price, qty, tradeTime, tradingDate });
const view = (t: ReturnType<typeof createTapeReducer>) => t.rows().map((r) => `${r.t} ${r.px}x${r.qty}`);
const D1 = "2026-11-09", D2 = "2026-11-10";

test("초기 목록은 받은 체결 시각 그대로 최신→과거로 보인다", () => {
  const tape = createTapeReducer();
  tape.seed([row("10:00:02", 101, 3), row("10:00:01", 100, 2)]);
  assert.deepEqual(view(tape), ["10:00:02 101x3", "10:00:01 100x2"]);
});

test("거래일이 있는 초기 목록: 늦게 와도 먼저 받은 실시간을 덮지 않고, 경계 시각 중복은 초기 목록 몫만 제거한다", () => {
  const tape = createTapeReducer();
  tape.push(row("10:00:00", 99, 1, D2)); // seed 보다 이른 실시간(이미 목록에 있다)
  tape.push(row("10:00:02", 101, 3, D2)); // seed 에도 있음
  tape.push(row("10:00:02", 101, 4, D2)); // 같은 초 다른 체결
  tape.push(row("10:00:03", 102, 5, D2));
  tape.seed([row("10:00:02", 101, 3, D2), row("10:00:01", 100, 2, D2)]);
  assert.deepEqual(view(tape), ["10:00:03 102x5", "10:00:02 101x4", "10:00:02 101x3", "10:00:01 100x2"]);
});

test("거래일이 있는 seed 뒤 실시간: 지연 도착한 중복은 버리고 같은 초의 새 체결·이후 체결은 추가한다", () => {
  const tape = createTapeReducer();
  tape.seed([row("10:00:02", 101, 3, D2), row("10:00:01", 100, 2, D2)]);
  tape.push(row("10:00:02", 101, 3, D2));
  tape.push(row("10:00:02", 101, 3, D2)); // 초기 목록 몫을 넘으므로 새 체결
  tape.push(row("10:00:01", 100, 2, D2));
  tape.push(row("10:00:04", 99, 1, D2));
  assert.deepEqual(view(tape), ["10:00:04 99x1", "10:00:02 101x3", "10:00:02 101x3", "10:00:01 100x2"]);
});

test("[검수 반례 B2] 이전 거래일 seed 가 다음 거래일의 실제 새 체결을 지우지 않는다(seed 뒤 도착·seed 보다 먼저 도착 둘 다)", () => {
  const after = createTapeReducer();
  after.seed([row("15:59:59", 100, 1, D1)]);
  after.push(row("09:30:00", 101, 2, D2));
  assert.deepEqual(view(after), ["09:30:00 101x2", "15:59:59 100x1"]);
  const before = createTapeReducer();
  before.push(row("09:30:00", 101, 2, D2));
  before.seed([row("15:59:59", 100, 1, D1)]);
  assert.deepEqual(view(before), ["09:30:00 101x2", "15:59:59 100x1"]);
});

test("거래일이 없는 초기 목록(국장)은 어떤 실시간 체결도 시각으로 지우지 않고, 먼저 받은 정확히 같은 행만 중복으로 본다", () => {
  const tape = createTapeReducer();
  tape.push(row("09:00:05", 101, 2, D2)); // 어제 15:30 seed 보다 시각이 이르지만 오늘의 새 체결
  tape.push(row("15:30:00", 100, 1, D2)); // seed 와 정확히 같은 행 — 중복
  tape.seed([row("15:30:00", 100, 1), row("15:29:00", 99, 4)]);
  tape.push(row("09:00:06", 102, 3, D2)); // seed 뒤 실시간은 항상 추가
  assert.deepEqual(view(tape), ["09:00:06 102x3", "09:00:05 101x2", "15:30:00 100x1", "15:29:00 99x4"]);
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

test("[검수 반례 B1] 조회 완료 A → 조회 중 B → A 복귀: A 는 다시 읽는다(완료 표시는 현재 리듀서와 같은 수명)", () => {
  const store = { key: "", seededKey: "", reducer: createTapeReducer() };
  const make = createTapeReducer;
  assert.equal(enterTapeContext(store, "A", make), "reset-and-fetch");
  store.seededKey = "A"; // A 조회 완료
  assert.equal(enterTapeContext(store, "A", make), "skip"); // 같은 문맥 재렌더·가시성 복귀는 다시 읽지 않는다
  assert.equal(enterTapeContext(store, "B", make), "reset-and-fetch"); // B 조회 중
  assert.equal(enterTapeContext(store, "A", make), "reset-and-fetch"); // 끝나기 전에 A 복귀 → 새 리듀서, 다시 읽는다
  assert.equal(store.seededKey, "");
  assert.equal(enterTapeContext(store, "A", make), "fetch"); // 같은 문맥에서 아직 못 읽었으면(취소됨) 다시 시도
});

test("[검수 관찰 C4] 안내는 문맥 키별로 남아, 같은 종목·축 재진입의 첫 렌더부터 그 키의 안내가 보이고 새 결과로만 바뀐다", () => {
  // 훅(useDeskLiveData)과 같은 규칙: 화면 안내 = tapeNoteOf(notes, 현재 키), 결과가 오면 withTapeNote(notes, 그 키, 안내).
  const A: TapeNote = { kind: "notice", text: "A 안내" }, A2: TapeNote = { kind: "failed", text: "A 실패" };
  let notes: TapeNotes = {};
  assert.equal(tapeNoteOf(notes, "A"), null); // 첫 진입: 아직 결과 없음
  notes = withTapeNote(notes, "A", A); // A 결과
  assert.equal(tapeNoteOf(notes, "B"), null); // B 진입(조회 중): A 의 안내가 B 에 새지 않는다
  const back = tapeNoteOf(notes, "A"); // A 재진입 첫 렌더 — 효과를 기다리지 않고 바로 A 안내
  assert.ok(back !== null);
  assert.equal(back.text, "A 안내");
  notes = withTapeNote(notes, "A", A2); // 새 결과가 오면 그것으로 바뀐다
  const replaced = tapeNoteOf(notes, "A");
  assert.ok(replaced !== null);
  assert.equal(replaced.kind, "failed");
  assert.equal(tapeNoteOf(notes, "B"), null);
});
