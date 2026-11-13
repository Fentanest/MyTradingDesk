import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import type { DeskCandle } from "../types";
import { deskFormingRender, deskLiveTickUpdate } from "./forming-render";
import { isNoTradeRow } from "./minute-display-candles";

/** IBM 1분 주간거래 모양: 거래가 있는 122봉 + 공급자가 연 마지막 칸(거래량 0 형성 행). */
function ibmRows(): DeskCandle[] {
  const start = 1_788_000_000 - (1_788_000_000 % 60);
  const rows: DeskCandle[] = Array.from({ length: 122 }, (_, i) => ({
    time: start + i * 60, open: 247, high: 247.2, low: 246.9, close: 247.1, volume: 40, origin: "ls", finality: "final",
  }));
  rows.push({ time: start + 122 * 60, open: 247.1, high: 247.1, low: 247.1, close: 247.1, volume: 0, origin: "ls", finality: "forming" });
  return rows;
}
const tickAt = (time: number) => ({ price: 247.5, tsSec: time + 20, tradeTs: time + 20, tradeVolume: 3, accVolume: null, code: "IBM", axis: "daytime" as const });
const render = (rows: DeskCandle[]) => deskFormingRender({ rows, forming: null, timeframe: "1m", theme: "light" as never, market: "us" });

test("요약 칸: 공급자 0거래량 형성 행이 마지막이면 계약대로 무거래(-)이고, 그 칸의 캔버스 봉도 같은 평평한 값이다", () => {
  const rows = ibmRows();
  const last = render(rows).candles.at(-1)!;
  assert.equal(isNoTradeRow(rows.find(r => r.time === last.time)), true);
  assert.equal(last.open, last.close);
});

test("요약 칸: 같은 칸에 실시간 틱이 오면 표시 봉은 거래가 있는 봉이고 요약 값과 같은 시점의 값이다", () => {
  const rows = ibmRows();
  const lastTime = rows.at(-1)!.time;
  const result = deskLiveTickUpdate({ rows, held: null, render: render(rows), policy: "server_authority", candleAxis: "daytime",
    deskChart: null, code: "IBM", timeframe: "1m", sample: tickAt(lastTime), theme: "light" as never, market: "us" });
  assert.equal(result.kind, "update");
  if (result.kind !== "update") return;
  assert.equal(result.bar.time, lastTime);
  assert.equal(result.bar.close, 247.5);
  // 틱이 반영된 표시 봉은 무거래가 아니다 — 패널은 이 봉으로 헤더를 쓴다(DeskChartPanel liveHeaderRef).
  assert.equal(isNoTradeRow(result.bar), false, JSON.stringify(result.bar));
});

test("요약 칸: 폴로 배열이 교체돼 보유 봉이 버려져도 다음 틱이 같은 칸을 거래 봉으로 복원한다", () => {
  const first = ibmRows();
  const lastTime = first.at(-1)!.time;
  const replaced = ibmRows(); // 새 배열(같은 내용): held.src !== rows 이므로 held=null
  const result = deskLiveTickUpdate({ rows: replaced, held: null, render: render(replaced), policy: "server_authority", candleAxis: "daytime",
    deskChart: null, code: "IBM", timeframe: "1m", sample: tickAt(lastTime), theme: "light" as never, market: "us" });
  assert.equal(result.kind, "update");
  if (result.kind === "update") assert.equal(isNoTradeRow(result.bar), false);
});

const pollOnly = (time: number) => ({ price: 247.3, tsSec: time + 25, code: "IBM", axis: null });
function apply(rows: DeskCandle[], held: DeskCandle | null, sample: Parameters<typeof deskLiveTickUpdate>[0]["sample"]) {
  return deskLiveTickUpdate({ rows, held, render: render(rows), policy: "server_authority", candleAxis: null,
    deskChart: null, code: "IBM", timeframe: "1m", sample, theme: "light" as never, market: "us" });
}

test("R2-2 체결 없는 가격 갱신(폴·저장값)은 무거래 칸을 거래 칸으로 바꾸지 않는다", () => {
  const rows = ibmRows();
  const result = apply(rows, null, pollOnly(rows.at(-1)!.time));
  if (result.kind === "update") assert.equal(isNoTradeRow(result.bar), true, JSON.stringify(result.bar));
});

test("R2-2 섞인 순서: 가격 갱신 → 체결 틱은 거래 칸, 체결 틱 → 가격 갱신은 거래 칸 유지", () => {
  const rows = ibmRows();
  const time = rows.at(-1)!.time;
  const afterPrice = apply(rows, null, pollOnly(time));
  const priceBar = afterPrice.kind === "update" ? afterPrice.bar : null;
  const trade = apply(rows, priceBar, { ...tickAt(time), axis: null });
  assert.equal(trade.kind, "update");
  if (trade.kind !== "update") return;
  assert.equal(isNoTradeRow(trade.bar), false);
  const later = apply(rows, trade.bar, pollOnly(time));
  if (later.kind === "update") assert.equal(isNoTradeRow(later.bar), false);
});
