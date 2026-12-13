import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { WatchBotExplainPanel } from "@/components/board/watch-bot/WatchBotExplainPanel";
import type { WatchBotSignalExplain } from "@/types/watch-bot";
import {
  explainActionLabel, explainStatus, explainStatusLabel, formatExplainBarTime, formatExplainOperand, formatExplainValue,
} from "./explain";

const explain: WatchBotSignalExplain = {
  evaluated_bar_ts: Date.parse("2026-12-11T01:05:00Z") / 1000,
  signal_action: "hold",
  signal_reason: "신호 없음",
  conditions: [
    { node_id: "c1", title: "RSI 과매도", status: "met", operator: "less_than", left_label: "rsi14", left_value: 28.5, right_label: "30", right_value: 30 },
    { node_id: "c2", title: "거래량 급증", status: "unmet", operator: "greater_than", left_label: "vol", left_value: 100, right_label: "volavg", right_value: 400 },
    { node_id: "c3", title: "추가 확인", status: "unreached" },
    { node_id: "c4", title: "이평 돌파", status: "error", operator: "greater_than", left_label: "ma20", left_value: null, right_label: "close", right_value: 71000, error: "지표·피연산자 값이 없습니다(자료 부족 또는 계산 불가)" },
  ],
  indicators: [
    { node_id: "i1", title: "RSI(14)", indicator_id: "rsi", series_target: "self", series_timeframe: "5m", value: 28.5 },
    { node_id: "i2", title: "MA20", indicator_id: "sma", series_target: "self", series_timeframe: "5m", value: null },
  ],
};

test("explain helpers never show a missing value as zero", () => {
  assert.equal(formatExplainValue(null), "-");
  assert.equal(formatExplainValue(undefined), "-");
  assert.equal(formatExplainValue(Number.NaN), "-");
  assert.equal(formatExplainValue(0), "0");
  assert.equal(formatExplainOperand("ma20", null), "ma20 -");
  assert.equal(formatExplainOperand("30", 30), "30");
  assert.equal(explainActionLabel("buy"), "매수");
  assert.equal(explainActionLabel("sell"), "매도");
  assert.equal(explainActionLabel("hold"), "관망");
  assert.equal(explainStatus("weird"), "error");
  assert.equal(explainStatusLabel("unreached"), "미도달");
  assert.equal(formatExplainBarTime(Date.parse("2026-12-11T01:05:00Z") / 1000, "kr"), "2026-12-11 10:05 KST");
  assert.equal(formatExplainBarTime(Date.parse("2026-12-11T15:05:00Z") / 1000, "us"), "2026-12-11 10:05 ET");
  assert.equal(formatExplainBarTime(null, "kr"), "-");
});

test("the Explain panel shows four condition states, the error text and `-` for missing operands", () => {
  const html = renderToStaticMarkup(createElement(WatchBotExplainPanel, { explain, market: "kr" }));
  for (const label of ["충족", "미충족", "미도달", "오류"]) assert.ok(html.includes(label), label);
  for (const status of ["met", "unmet", "unreached", "error"]) assert.ok(html.includes(`data-status="${status}"`), status);
  assert.ok(html.includes("지표·피연산자 값이 없습니다(자료 부족 또는 계산 불가)"));
  assert.ok(html.includes("ma20 -"));
  assert.ok(!html.includes("ma20 0"));
  assert.ok(html.includes("2026-12-11 10:05 KST"));
  assert.ok(html.includes("관망"));
  assert.ok(html.includes("RSI(14)") && html.includes("28.5"));
  // an unreached condition shows no operands
  assert.ok(!html.includes("추가 확인</strong><span"));
});

test("without a record the panel says so instead of inventing values", () => {
  const html = renderToStaticMarkup(createElement(WatchBotExplainPanel, { explain: null, market: "us" }));
  assert.ok(html.includes("아직 이 종목의 판단 근거가 기록되지 않았습니다"));
});
