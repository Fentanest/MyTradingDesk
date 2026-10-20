import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  RUN_STATUS_META,
  alphaQuotaNotice,
  createFlightGate,
  statusCountText,
  defaultProvider,
  formatAgentTicker,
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
import { createNameLookups, lookupAgentTicker, type AgentTickerLookup } from "./ticker-names";
import { OperatorAuthDialog } from "./OperatorAuthDialog";
import { clearPendingSubmit, createOutcome, pendingFor, readPendingSubmit } from "./pending-submit";
import type { TradingAgentsCreateRunRequest } from "@/lib/api/trading-agents";

test("UI-069 잔여 배지는 데이터 조회 추정 횟수와 한도 감지를 구분한다", () => {
  const quota = { et_day_calls: 7, rolling_24h_calls: 9, estimated_remaining: 16, authoritative: false as const, rate_limit_detected_at: null };
  assert.equal(alphaQuotaNotice(quota), "분석 데이터 조회 잔여 약 16/25회");
  assert.equal(alphaQuotaNotice({ ...quota, rate_limit_detected_at: "2026-10-13T02:00:00Z" }), "분석 데이터 조회 한도 도달");
  assert.equal(alphaQuotaNotice(null), "분석 데이터 조회 잔여 확인 중");
});

test("UI-067 인증 입력은 관리자 모달을 열 때만 렌더링한다", () => {
  const props = { token: "", onTokenChange: () => {}, onClose: () => {} };
  assert.equal(renderToStaticMarkup(createElement(OperatorAuthDialog, { ...props, open: false })), "");
  const open = renderToStaticMarkup(createElement(OperatorAuthDialog, { ...props, open: true }));
  assert.match(open, /<dialog[^>]*aria-labelledby="agents-auth-title"/);
  assert.match(open, /type="password"/);
  assert.match(open, /인증 해제/);
});

test("AG-07 인증 창은 확인 버튼이 있고 인증 전에는 인증 해제·인증이 잠긴다", () => {
  const props = { onTokenChange: () => {}, onClose: () => {}, open: true };
  const empty = renderToStaticMarkup(createElement(OperatorAuthDialog, { ...props, token: "" }));
  assert.match(empty, /<button[^>]*type="button"[^>]*disabled=""[^>]*>인증 해제<\/button>/);
  assert.match(empty, /<button class="ds-btn ds-btn--primary" type="submit" disabled="">인증<\/button>/);
  const filled = renderToStaticMarkup(createElement(OperatorAuthDialog, { ...props, token: "abc" }));
  assert.match(filled, /<button class="ds-btn ds-btn--primary" type="submit">인증<\/button>/);
  assert.match(filled, /<button class="ds-btn ds-btn--utility" type="button">인증 해제<\/button>/);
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
  assert.equal(requestErrorText(Object.assign(new Error("Unauthorized"), { statusCode: 401 })), "관리자 인증이 맞지 않습니다. 관리자 인증을 다시 입력하세요.");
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

function memoryStore() {
  const map = new Map<string, string>();
  return { getItem: (k: string) => map.get(k) ?? null, setItem: (k: string, v: string) => void map.set(k, v), removeItem: (k: string) => void map.delete(k) };
}
const runInput: TradingAgentsCreateRunRequest = {
  ticker: "005930.KS", analysis_date: "2026-10-21", analysts: ["market"], research_depth: 3, llm_provider: "deepseek",
  backend_url: null, quick_model: "q", deep_model: "d", market_profile: "auto", output_language: "Korean",
  checkpoint_enabled: false, clear_checkpoints: false,
};

test("F3-1 응답 유실 뒤 다시 시도·화면 재진입은 같은 요청 번호 — 번호로 중복을 거르는 서버에서 생성 1건", () => {
  const store = memoryStore();
  let seq = 0;
  const makeId = () => `id-${++seq}`;
  const serverIds = new Set<string>();
  let created = 0;
  const serverCreate = (id: string) => { if (!serverIds.has(id)) { serverIds.add(id); created += 1; } };
  // 첫 제출 — 서버는 접수했지만 응답이 유실(망 오류)
  const first = pendingFor(runInput, "삼성전자 (005930)", makeId, store);
  serverCreate(first.id);
  assert.equal(createOutcome(new TypeError("Failed to fetch")), "uncertain");
  // 같은 화면에서 다시 시도
  const retry = pendingFor({ ...runInput }, "삼성전자 (005930)", makeId, store);
  serverCreate(retry.id);
  // 화면을 떠났다 돌아온 새 화면(같은 세션 저장소)에서 같은 입력으로 다시 시작
  assert.equal(readPendingSubmit(store)?.id, first.id);
  const remount = pendingFor({ ...runInput }, "삼성전자 (005930)", makeId, store);
  serverCreate(remount.id);
  assert.deepEqual([retry.id, remount.id], [first.id, first.id]);
  assert.equal(created, 1);
});

test("F3-2 확정 실패(서버 응답)·성공 뒤나 다른 입력은 새 요청 번호", () => {
  const store = memoryStore();
  let seq = 0;
  const makeId = () => `id-${++seq}`;
  const first = pendingFor(runInput, "삼성전자 (005930)", makeId, store);
  assert.equal(createOutcome(Object.assign(new Error("bad"), { statusCode: 422 })), "failed");
  assert.equal(createOutcome(Object.assign(new Error("gw"), { statusCode: 504 })), "uncertain");
  clearPendingSubmit(first.id, store);
  assert.equal(readPendingSubmit(store), null);
  const next = pendingFor(runInput, "삼성전자 (005930)", makeId, store);
  assert.notEqual(next.id, first.id);
  const other = pendingFor({ ...runInput, ticker: "000660.KS" }, "SK하이닉스 (000660)", makeId, store);
  assert.notEqual(other.id, next.id);
  clearPendingSubmit(next.id, store);
  assert.equal(readPendingSubmit(store)?.id, other.id, "다른 요청 기록은 지우지 않는다");
});
