import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import {
  createAgentFetcher,
  createContextFetchers,
  createNoticeStream,
  orderTimeLabel,
  quoteStreamCodes,
} from "./domain-factories";
import type { DeskLiveContext, DeskLiveStreamContext, DeskNoticeContext } from "./types";

test("주문 시각 라벨은 숫자 추출·원문 반환을 유지한다", () => {
  assert.equal(orderTimeLabel("09:12:34"), "09:12:34");
  assert.equal(orderTimeLabel("091234"), "09:12:34");
  assert.equal(orderTimeLabel("bad"), "bad");
});

test("에이전트 팩토리는 정규화·5건 인자·순서·빈 문구·실패를 보존한다", async () => {
  const calls: unknown[] = [];
  const rows = [{ run_id: "r1", analysis_date: "2026-09-24", signal: "Overweight", thesis: { summary: "thesis" } }];
  let result: { items?: typeof rows } = { items: rows };
  const fetcher = createAgentFetcher({
    normalizeCode: (code) => code.trim().toUpperCase(),
    emptyNote: "빈 문구",
    lookup: async (params) => { calls.push(params); return result; },
    reportPath: (id) => { calls.push(id); return `/report/${id}`; },
  });
  const ctx = { code: " nvda " } as DeskLiveContext;
  assert.deepEqual(await fetcher(ctx), {
    overlay: { agentReports: [{ runId: "r1", date: "2026-09-24", signal: "Overweight", tone: 1, summary: "thesis", href: "/report/r1" }] },
    partialNote: undefined,
  });
  assert.deepEqual(calls, [{ ticker: "NVDA", limit: 5 }, "r1"]);
  result = { items: [] };
  assert.deepEqual(await fetcher(ctx), { overlay: { agentReports: [] }, partialNote: "빈 문구" });
  const failure = new Error("lookup failed");
  const failed = createAgentFetcher({
    normalizeCode: (code) => code,
    emptyNote: "빈 문구",
    lookup: async () => { throw failure; },
    reportPath: (id) => id,
  });
  await assert.rejects(failed(ctx), (error) => error === failure);
});

test("컨텍스트 네 매퍼는 같은 market/code/signal을 한 번씩 전달하고 실패를 그대로 넘긴다", async () => {
  const calls: unknown[] = [];
  const signal = new AbortController().signal;
  const failure = new Error("mapper failed");
  const loader = (name: string) => async (market: "kr" | "us", code: string, passed?: AbortSignal) => {
    calls.push([name, market, code, passed]);
    if (name === "financials") throw failure;
    return { overlay: {} };
  };
  const fetchers = createContextFetchers({
    market: "us", normalizeCode: (code) => code.trim().toUpperCase(),
    news: loader("news"), community: loader("community"),
    stockInfo: loader("stockInfo"), financials: loader("financials"),
  });
  const ctx = { code: " aapl ", signal } as DeskLiveContext;
  await fetchers.fetchNews(ctx);
  await fetchers.fetchCommunity(ctx);
  await fetchers.fetchStockInfo(ctx);
  await assert.rejects(fetchers.fetchFinancials(ctx), (error) => error === failure);
  assert.deepEqual(calls, ["news", "community", "stockInfo", "financials"].map((name) => [name, "us", "AAPL", signal]));
});

test("스트림 코드 집합만 정규화·중복 제거·정렬하고 입력을 유지한다", () => {
  const ctx = { code: " a ", codes: ["b", " A ", ""] } as DeskLiveStreamContext;
  assert.deepEqual(quoteStreamCodes(ctx, (code) => code.trim().toUpperCase()), ["A", "B"]);
  assert.deepEqual(ctx.codes, ["b", " A ", ""]);
});

test("통보 선언은 모드별 TR·정규화와 원래 콜백·정리 함수를 그대로 전달한다", () => {
  const calls: unknown[] = [];
  const cleanup = () => { calls.push("cleanup"); };
  const onNotice = () => {};
  const onStatus = () => {};
  const normalizeCode = (code: string) => code.trim();
  const stream = createNoticeStream({
    trIdForMode: (mode) => mode === "prod" ? "H0STCNI0" : "H0STCNI9",
    normalizeCode,
    openStream: (options) => { calls.push(options); return cleanup; },
  });
  const ctx = { mode: "prod" } as DeskNoticeContext;
  assert.equal(stream(ctx, onNotice, onStatus), cleanup);
  assert.deepEqual(calls[0], { ctx, trId: "H0STCNI0", normalizeCode, onNotice, onStatus });
  cleanup();
  assert.equal(calls[1], "cleanup");
  stream({ mode: "demo" } as DeskNoticeContext, onNotice, onStatus);
  assert.equal((calls[2] as { trId: string }).trId, "H0STCNI9");
});

test("recorded history shares empty, row-filter and failure handling with source clock labels", async () => {
  const { fetchRecordedTrendHistory } = await import("./domain-factories");
  const empty = { market: "domestic" as const, symbol: "005930", dates: ["2026-11-04"], series: null };
  assert.deepEqual(await fetchRecordedTrendHistory(async () => ({ status: "success", data: empty }), String, "조회 실패"), {
    dates: ["2026-11-04"], selectedDate: null, points: null,
  });
  const data = { ...empty, selected_date: "2026-11-04", series: {
    market: "domestic" as const, symbol: "005930", date: "2026-11-04",
    points: [{ timestamp: 1, price: 123 }, { timestamp: NaN, price: 456 }, { timestamp: 2, price: 0 }],
  } };
  const result = await fetchRecordedTrendHistory(async () => ({ status: "success", data }), ts => `source-clock:${ts}`, "조회 실패");
  assert.deepEqual(result, { dates: ["2026-11-04"], selectedDate: "2026-11-04", points: [{ t: "source-clock:1", value: 123 }] });
  await assert.rejects(fetchRecordedTrendHistory(async () => ({ status: "error" }), String, "저장 기록 조회 실패"), /저장 기록 조회 실패/);
  const failure = new Error("transport failed");
  await assert.rejects(fetchRecordedTrendHistory(async () => { throw failure; }, String, "조회 실패"), error => error === failure);
});
