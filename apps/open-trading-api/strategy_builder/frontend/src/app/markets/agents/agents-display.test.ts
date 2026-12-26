import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import {
  reportSummary,
  RUN_STATUS_META,
  alphaQuotaNotice,
  createFlightGate,
  statusCountText,
  defaultProvider,
  effectiveAgentStatus,
  formatAgentTicker,
  formatRunCompletedTime,
  formatRunModels,
  formatRunRequestedTime,
  mergeSelectedRun,
  formatRunTime,
  messageContentText,
  formatRunTime as formatMessageTime,
  modelOptionLabel,
  outputLanguageLabel,
  parseAgentTicker,
  providerUsable,
  requestErrorText,
  toneBadge,
} from "./agents-display";
import { createNameLookups, lookupAgentTicker, agentTickerRegistrationError, type AgentTickerLookup } from "./ticker-names";
import { createPendingStore, isUncertainFailure, resendConfirmText, settlesOnError } from "./pending-submit";
import type { TradingAgentsCreateRunRequest } from "@/lib/api/trading-agents";

test("UI-069 잔여 배지는 데이터 조회 추정 횟수와 한도 감지를 구분한다", () => {
  const quota = { et_day_calls: 7, rolling_24h_calls: 9, estimated_remaining: 16, authoritative: false as const, rate_limit_detected_at: null };
  assert.equal(alphaQuotaNotice(quota), "분석 데이터 조회 잔여 약 16/25회");
  assert.equal(alphaQuotaNotice({ ...quota, rate_limit_detected_at: "2026-10-13T02:00:00Z" }), "분석 데이터 조회 한도 도달");
  assert.equal(alphaQuotaNotice(null), "분석 데이터 조회 잔여 확인 중");
});

test("AG-03 완료는 성공 색, 실패는 위험 색 — 가격 상승·하락 색을 쓰지 않는다", () => {
  const completed = toneBadge(RUN_STATUS_META.completed.tone);
  const failed = toneBadge(RUN_STATUS_META.failed.tone);
  assert.equal(completed.dot, "ds-dot ds-dot--live");
  assert.equal(completed.color, "var(--ds-success)");
  assert.equal(failed.dot, "ds-dot ds-dot--danger");
  assert.equal(failed.color, "var(--ds-danger)");
  for (const badge of [completed, failed]) assert.doesNotMatch(badge.className, /ds-badge--(up|down)/);
});

test("AG-04 실행 시각은 존이 있으면 KST 로 채우고, 존 없는 값은 추정하지 않는다", () => {
  assert.equal(formatRunTime("2026-08-29T09:28:37+09:00"), "2026-08-29 09:28 KST");
  assert.equal(formatRunTime("2026-08-29T00:28:37Z"), "2026-08-29 09:28 KST");
  assert.equal(formatRunTime("2026-08-29T09:28:37"), "—");
  assert.equal(formatRunTime(null), "—");
});

test("AG-05 종목은 이름+코드, 이름이 없으면 코드만 — .KS 접미사는 보이지 않는다", () => {
  assert.deepEqual(parseAgentTicker("005930"), { kind: "kr", code: "005930", suffix: null });
  assert.deepEqual(parseAgentTicker(" 000660.ks "), { kind: "kr", code: "000660", suffix: "KS" });
  assert.deepEqual(parseAgentTicker("spcx"), { kind: "other", symbol: "SPCX" });
  assert.equal(parseAgentTicker("  "), null);
  assert.equal(formatAgentTicker("000660.KS", "SK하이닉스"), "SK하이닉스 (000660)");
  assert.equal(formatAgentTicker("000660.KS", null), "000660");
  assert.equal(formatAgentTicker("SPCX", "스페이스X"), "스페이스X (SPCX)");
});

test("AG-05 종목 확인은 시장으로 접미사를 고르고, 없음과 조회 실패를 구분한다", async () => {
  const kosdaq = await lookupAgentTicker("247540", async <T>() => ({ data: { code: "247540", name: "에코프로비엠", exchange: "kosdaq" } }) as T);
  assert.deepEqual(kosdaq, { status: "found", ticker: "247540.KQ", name: "에코프로비엠", market: "코스닥" });
  const unknownMarket = await lookupAgentTicker("247540", async <T>() => ({ data: { code: "247540", name: "에코프로비엠" } }) as T);
  assert.deepEqual(unknownMarket, { status: "found", ticker: "247540", name: "에코프로비엠", market: null });
  const prefixed = await lookupAgentTicker("A247540", async <T>() => ({ data: { code: "247540", name: "에코프로비엠" } }) as T);
  assert.deepEqual(prefixed, { status: "found", ticker: "247540", name: "에코프로비엠", market: null });
  const missing = await lookupAgentTicker("999999", async () => { throw Object.assign(new Error("not found"), { statusCode: 404 }); });
  assert.deepEqual(missing, { status: "not_found" });
  const offline = await lookupAgentTicker("005930", async () => { throw new TypeError("Failed to fetch"); });
  assert.deepEqual(offline, { status: "failed" });
  const us = await lookupAgentTicker("SPCX", async <T>() => ({ items: [{ symbol: "ELOL", name: "다른 종목" }, { symbol: "SPCX", korean_name: "스페이스X" }] }) as T);
  assert.deepEqual(us, { status: "found", ticker: "SPCX", name: "스페이스X", market: null });
});

test("AG-06 기본 공급자는 키가 설정된 첫 공급자이고, 없으면 기본값을 두지 않는다", () => {
  const providers = [
    { provider: "openai", env_var: "OPENAI_API_KEY" },
    { provider: "ollama", env_var: null },
    { provider: "deepseek", env_var: "DEEPSEEK_API_KEY" },
  ];
  assert.equal(defaultProvider(providers, { OPENAI_API_KEY: false, DEEPSEEK_API_KEY: true })?.provider, "deepseek");
  assert.equal(defaultProvider(providers, { OPENAI_API_KEY: true, DEEPSEEK_API_KEY: true })?.provider, "openai");
  assert.equal(defaultProvider(providers, { OPENAI_API_KEY: false, DEEPSEEK_API_KEY: false }), null);
  assert.equal(providerUsable(providers[0], { OPENAI_API_KEY: false }), false);
  assert.equal(providerUsable(providers[1], {}), true);
  assert.equal(modelOptionLabel({ value: "gpt-5.6-luna", label: "GPT-5.6 Luna - Fast, cost-efficient frontier" }), "GPT-5.6 Luna");
  assert.equal(modelOptionLabel({ value: "custom", label: "Custom model ID" }), "직접 입력");
  assert.equal(outputLanguageLabel("Korean"), "한국어");
});

test("화면 오류는 영문 원문·내부 주소 대신 상태별 문구", () => {
  assert.equal(requestErrorText(Object.assign(new Error("Unauthorized"), { statusCode: 401 })), "권한 확인에 실패했습니다. 다시 로그인하세요.");
  assert.equal(requestErrorText(new TypeError("Failed to fetch")), "분석 서버에 요청하지 못했습니다. 잠시 후 다시 시도하세요.");
  const failed = messageContentText({ type: "오류", content: "context-service 번들 요청 실패 (http://context-service:8003/api/context/kr/000660.KS/bundle): HTTPError: 502" });
  assert.equal(failed, "분석 자료를 받지 못해 분석을 중단했습니다.");
  assert.equal(messageContentText({ type: "시스템", content: "분석 날짜: 2026-08-29" }), "분석 날짜: 2026-08-29");
});

test("F1-1 등록 과정(종목 확인 대기 포함) 중 두 번째 시작은 들어오지 못하고, 끝난 뒤에는 다시 된다", async () => {
  const gate = createFlightGate();
  let created = 0;
  let release!: () => void;
  const tickerCheck = new Promise<void>((resolve) => { release = resolve; });
  const first = gate.run(async () => { await tickerCheck; created += 1; });
  const second = await gate.run(async () => { created += 1; });
  assert.equal(second, false);
  release();
  assert.equal(await first, true);
  assert.equal(created, 1);
  assert.equal(await gate.run(async () => { created += 1; }), true);
  assert.equal(created, 2);
  await assert.rejects(gate.run(async () => { throw new Error("등록 실패"); }));
  assert.equal(await gate.run(async () => {}), true, "실패 뒤에도 잠김이 풀린다");
});

test("F1-2 이름 조회 실패는 다음 갱신 때 다시 묻고, 받은 이름은 다시 묻지 않는다", async () => {
  const calls: string[] = [];
  let online = false;
  const lookups = createNameLookups(async (ticker): Promise<AgentTickerLookup> => {
    calls.push(ticker);
    return online ? { status: "found", ticker, name: "SK하이닉스", market: "코스피" } : { status: "failed" };
  });
  const names: Record<string, string | null> = {};
  const settle = () => new Promise((resolve) => setImmediate(resolve));
  lookups(["000660.KS"], (ticker, name) => { names[ticker] = name; });
  await settle();
  assert.deepEqual(names, {});
  online = true;
  lookups(["000660.KS"], (ticker, name) => { names[ticker] = name; });
  await settle();
  assert.equal(names["000660.KS"], "SK하이닉스");
  lookups(["000660.KS"], () => {});
  await settle();
  assert.equal(calls.length, 2);
});

test("F1-3 성공 응답이 없으면 상태 집계는 0 이 아니라 「—」", () => {
  assert.equal(statusCountText(null, "failed"), "—");
  assert.equal(statusCountText({}, "failed"), "0");
  assert.equal(statusCountText({ completed: 4 }, "completed"), "4");
});

test("F2-1 화면 해제 뒤 도착한 종목 확인은 확인 창·등록으로 넘어가지 않고, 새 화면의 제출은 진행된다", async () => {
  const oldScreen = createFlightGate();
  let created = 0;
  let release!: () => void;
  const delayedCheck = new Promise<void>((resolve) => { release = resolve; });
  const pending = oldScreen.run(async (current) => { await delayedCheck; if (!current()) return; created += 1; });
  oldScreen.close();
  const newScreen = createFlightGate();
  await newScreen.run(async (current) => { if (!current()) return; created += 1; });
  release();
  await pending;
  assert.equal(created, 1);
  const stays = createFlightGate();
  assert.equal(await stays.run(async (current) => { await Promise.resolve(); assert.equal(current(), true); }), true);
});

test("F2-2 첫 목록 조회 실패 등 회차가 끝났는데 잔여 값이 없으면 「조회 실패」, 아직 조회 중이면 「확인 중」", () => {
  assert.equal(alphaQuotaNotice(null, true), "분석 데이터 조회 잔여 조회 실패");
  assert.equal(alphaQuotaNotice(null, false), "분석 데이터 조회 잔여 확인 중");
});

test("F2-3 실행 기록 시각은 UTC ISO 를 KST 로, 존 없는 값·null 은 「—」", () => {
  assert.equal(formatMessageTime("2026-10-21T01:17:07Z"), "2026-10-21 10:17 KST");
  assert.equal(formatMessageTime("10:17:07"), "—");
  assert.equal(formatMessageTime(null), "—");
});

function memoryStorage() {
  const map = new Map<string, string>();
  const storage = {
    available: true,
    failWrites: false,
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => { if (storage.failWrites) throw new Error("QuotaExceededError"); map.set(k, v); },
  };
  return storage;
}
const runInput: TradingAgentsCreateRunRequest = {
  ticker: "005930.KS", analysis_date: "2026-10-21", analysts: ["market"], research_depth: 3, llm_provider: "deepseek",
  backend_url: null, quick_model: "q", deep_model: "d", market_profile: "auto", output_language: "Korean",
  checkpoint_enabled: false, clear_checkpoints: false,
};
const otherInput: TradingAgentsCreateRunRequest = { ...runInput, ticker: "000660.KS" };

/**
 * 화면 sendCreate·시작 흐름과 같은 기록 처리 + 번호로 중복을 거르는 서버.
 * 미확인 기록이 있으면 시작 때 선택(choice)을 받는다 — prompts 에 기록.
 */
function harness(storage = memoryStorage()) {
  let seq = 0;
  const created = new Set<string>();
  const prompts: string[] = [];
  const store = createPendingStore(() => (storage.available ? storage : null), () => `id-${++seq}`);
  const start = (payload: TradingAgentsCreateRunRequest, reply: "ok" | "lost" | number, choice: "resend" | "new" = "resend") => {
    const unsettled = store.defaultFor(payload);
    if (unsettled) prompts.push(unsettled.id);
    const target = unsettled && choice === "resend" ? unsettled : store.newPending(payload, payload.ticker);
    return deliver(target.id, reply);
  };
  const deliver = (id: string, reply: "ok" | "lost" | number) => {
    const target = store.list().find((record) => record.id === id)!;
    const attempt = store.markAttempt(target);
    if (reply === "ok" || reply === "lost") created.add(id);
    if (reply === "ok") store.resolve(id);
    else if (settlesOnError(Object.assign(new Error("x"), { statusCode: reply === "lost" ? undefined : reply }), attempt)) store.resolve(id);
    return id;
  };
  return { store, start, deliver, created, prompts, storage };
}

test("F4-1 A 유실 → B 제출(새 분석 선택) → A 재시도(이전 요청 선택): A 는 같은 번호, 생성 1건", () => {
  const h = harness();
  const a1 = h.start(runInput, "lost");
  h.start(otherInput, "ok", "new");
  const a2 = h.start(runInput, "ok");
  assert.equal(a2, a1);
  assert.deepEqual(h.prompts, [a1, a1], "미확인 A 가 있는 동안 시작마다 확인을 받는다");
});

test("F4-2 재전송 401 → 인증 수정 후 재시도: 기록 유지, 같은 번호, 생성 1건", () => {
  const h = harness();
  const a1 = h.start(runInput, "lost");
  h.start(runInput, 401);
  assert.equal(h.store.list().length, 1, "재전송 거절은 확정이 아니다");
  assert.equal(h.start(runInput, "ok"), a1);
  assert.equal(h.store.list().length, 0);
});

test("F4-4 세션 저장 실패 → 같은 화면 재시도: 메모리 기록으로 같은 번호", () => {
  const storage = memoryStorage();
  storage.failWrites = true;
  const h = harness(storage);
  const a1 = h.start(runInput, "lost");
  assert.equal(h.start(runInput, "ok"), a1);
});

test("F4-5 (정상 대조) 미확인 없음 → 확인 없이 새 번호 / 최초 전송 422 는 확정", () => {
  const h = harness();
  const a1 = h.start(runInput, 422);
  assert.equal(h.store.list().length, 0);
  const a2 = h.start(runInput, "ok");
  assert.notEqual(a2, a1);
  assert.deepEqual(h.prompts, [], "미확인 기록이 없으면 확인창 없음");
  assert.equal(settlesOnError(Object.assign(new Error("x"), { statusCode: 422 }), 2), false);
});

test("F6-1 별칭(BTCUSD → BTC-USD)처럼 입력이 달라도 미확인 요청이 있으면 확인을 받는다", () => {
  const h = harness();
  const a1 = h.start({ ...runInput, ticker: "BTCUSD", analysts: ["market", "fundamentals"] }, "lost");
  assert.equal(h.store.defaultFor({ ...runInput, ticker: "BTC-USD", analysts: ["market"] })?.id, a1);
  h.start({ ...runInput, ticker: "BTC-USD", analysts: ["market"] }, "ok");
  assert.deepEqual(h.prompts, [a1]);
  assert.equal(h.created.size, 1, "이전 요청 다시 보내기를 고르면 같은 번호 — 생성 1건");
});

test("F6-2 A 저장 → 저장소 접근 불가 → A 확정 → 접근 회복: A 는 되살아나지 않는다 / 쓰기 실패 뒤 새로 고침의 옛 기록은 확인으로만", () => {
  const storage = memoryStorage();
  const h = harness(storage);
  const a1 = h.start(runInput, "lost");
  storage.available = false;
  h.start(runInput, "ok");
  storage.available = true;
  assert.equal(h.store.list().length, 0);
  assert.equal(h.store.defaultFor(runInput), null, "확정된 A 로 확인창이 뜨지 않는다");
  // 확정 삭제를 저장하지 못한 채 새로 고침 → 옛 A 기록이 남아도 자동 재전송 없이 확인으로만, 새 분석은 새 번호.
  storage.failWrites = true;
  const reloaded = createPendingStore(() => storage, () => "fresh-id");
  assert.equal(reloaded.defaultFor(runInput)?.id, a1, "저장소의 옛 기록은 확인창의 기본 선택으로만 보인다");
  assert.equal(reloaded.newPending(runInput, "x").id, "fresh-id");
});

test("F6-3 재전송 확인 문구 — 경과 시간·접수 미확인·과금 가능성만, 보장 문장 없음 / 502·504·망 오류는 불확실", () => {
  let clock = Date.UTC(2026, 9, 21, 0, 0, 0);
  const store = createPendingStore(() => memoryStorage(), () => "id-1", () => clock);
  const pending = store.newPending(runInput, "삼성전자 (005930)");
  store.markAttempt(pending);
  clock += 2 * 60 * 60 * 1000;
  store.markAttempt(pending);
  const record = store.list()[0];
  const text = resendConfirmText(record, clock);
  assert.equal(text, "삼성전자 (005930) · 처음 보낸 지 2시간 0분 · 접수 결과를 확인하지 못했습니다. 새로 보내면 새 분석으로 실행되어 AI 사용량(요금)이 발생할 수 있습니다.");
  assert.doesNotMatch(text, /새로 만들지 않|24시간/);
  assert.match(resendConfirmText({ ...record, firstSentAt: undefined }, clock), /보낸 시각 없음/);
  for (const status of [502, 504, undefined]) assert.equal(isUncertainFailure(Object.assign(new Error("x"), { statusCode: status })), true);
  assert.equal(isUncertainFailure(Object.assign(new Error("x"), { statusCode: 500 })), false);
});

test("AI registration requires a found symbol regardless of market or explicit suffix", async () => {
  for (const input of ["005930.KS", "IBM"]) {
    const missing = await lookupAgentTicker(input, async <T>() => ({ data: null, items: [] }) as T);
    assert.match(agentTickerRegistrationError(missing)!, /종목을 찾지 못/);
    const failed = await lookupAgentTicker(input, async () => { throw new TypeError("offline"); });
    assert.match(agentTickerRegistrationError(failed)!, /종목을 확인하지 못/);
  }
  assert.equal(agentTickerRegistrationError({ status: "found", ticker: "IBM", name: "IBM", market: null }), null);
});

test("report summaries remove Markdown before applying the excerpt limit", () => {
  assert.equal(reportSummary("### 결론\n**Action**: `매수`\n- [근거](https://example.invalid)"), "결론 Action: 매수 근거");
  assert.equal(reportSummary("## US\n**Reasoning**: _Hold_"), "US Reasoning: Hold");
  assert.equal(reportSummary("__Buy__ now"), "Buy now");
  assert.equal(reportSummary("_Hold_**Buy**"), "HoldBuy");
  assert.equal(reportSummary("지표 rsi_14_value 와 max_drawdown 유지"), "지표 rsi_14_value 와 max_drawdown 유지");
  assert.equal(reportSummary("**" + "가".repeat(241) + "**"), "가".repeat(240) + "…");
});


test("P3-2 cancelled/failed in_progress agents show 중단됨 instead of active 진행 중", () => {
  assert.deepEqual(effectiveAgentStatus("cancelled", "in_progress"), { label: "중단됨", tone: "idle" });
  assert.deepEqual(effectiveAgentStatus("failed", "in_progress"), { label: "중단됨", tone: "fail" });
  assert.deepEqual(effectiveAgentStatus("running", "in_progress"), { label: "진행 중", tone: "active" });
  assert.deepEqual(effectiveAgentStatus("completed", "completed"), { label: "완료", tone: "ok" });
});

test("P3-2 selected summary merge keeps detail timestamps/request/context while refreshing status and queue", () => {
  const detail = {
    run_id: "r1", status: "running", ticker: "005930", created_at: "2026-12-18T01:00:00Z",
    started_at: "2026-12-18T01:01:00Z", completed_at: "2026-12-18T01:05:00Z",
    request: { ticker: "005930", quick_model: "q", deep_model: "d", llm_provider: "qwen" },
    context_bundle_status: "ok", context_bundle_source_status: { news: "ok" },
    messages: [{ type: "시스템", content: "restored" }],
  } as never;
  const summary = {
    run_id: "r1", status: "completed", ticker: "005930", created_at: null,
    started_at: null, completed_at: null, queue_position: null, request: null,
    context_bundle_status: null, agent_status: { "뉴스 분석가": "completed" },
  } as never;
  const merged = mergeSelectedRun(summary, detail)!;
  assert.equal(merged.status, "completed");
  assert.equal(merged.queue_position, null);
  assert.equal(merged.created_at, "2026-12-18T01:00:00Z");
  assert.equal(merged.started_at, "2026-12-18T01:01:00Z");
  assert.equal(merged.completed_at, "2026-12-18T01:05:00Z");
  assert.deepEqual(merged.request, { ticker: "005930", quick_model: "q", deep_model: "d", llm_provider: "qwen" });
  assert.equal(merged.context_bundle_status, "ok");
  assert.deepEqual(merged.context_bundle_source_status, { news: "ok" });
  assert.deepEqual(merged.messages, [{ type: "시스템", content: "restored" }]);
  assert.equal(mergeSelectedRun(null, detail), null);
});

test("P3-2 run model formatting reads modern and legacy keys and treats restored-only records as 기록 없음", () => {
  const providers = [{ provider: "qwen", label: "Qwen", models: { quick: [], deep: [] } }] as never;
  assert.equal(formatRunModels(null, providers, false), "—");
  assert.equal(formatRunModels(null, providers, true), "기록 없음");
  assert.equal(formatRunModels({ ticker: "005930", analysis_date: "2026-12-18", analysts: [] } as never, providers, true), "기록 없음");
  assert.equal(formatRunModels({ llm_provider: "qwen", quick_model: "q1", deep_model: "d1" } as never, providers, true), "Qwen (해외) · q1 / d1");
  assert.equal(formatRunModels({ quick_think_llm: "q0", deep_think_llm: "d0" } as never, providers, true), "— · q0 / d0");
});

test("BB-WTS-UI-019 & BB-FE-043: 실행 시각 폴백과 실행 내역 행 키보드 접근성 계약", () => {
  assert.equal(
    formatRunRequestedTime({ created_at: null, started_at: "2026-12-18T01:01:00Z", completed_at: null }),
    "2026-12-18 10:01 KST",
  );
  assert.equal(
    formatRunCompletedTime({ created_at: null, started_at: null, completed_at: null, finished_at: "2026-12-18T01:05:00Z", status: "completed" }),
    "2026-12-18 10:05 KST",
  );
  assert.equal(
    formatRunCompletedTime({ created_at: null, started_at: null, completed_at: null, status: "running" }),
    "진행 중",
  );
  assert.equal(
    formatRunCompletedTime({ created_at: null, started_at: null, completed_at: null, status: "queued", queue_position: 2 }),
    "대기 2번",
  );
  assert.equal(
    formatRunCompletedTime({ created_at: null, started_at: null, completed_at: null, status: "failed" }),
    "기록 없음",
  );
});
