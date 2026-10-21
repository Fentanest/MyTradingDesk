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
import { createPendingStore, resendConfirmText, settlesOnError, type PendingSubmit } from "./pending-submit";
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

function memoryStorage(failWrites = false) {
  const map = new Map<string, string>();
  const storage = {
    failWrites,
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => { if (storage.failWrites) throw new Error("QuotaExceededError"); map.set(k, v); },
    removeItem: (k: string) => void map.delete(k),
  };
  return storage;
}
const runInput: TradingAgentsCreateRunRequest = {
  ticker: "005930.KS", analysis_date: "2026-10-21", analysts: ["market"], research_depth: 3, llm_provider: "deepseek",
  backend_url: null, quick_model: "q", deep_model: "d", market_profile: "auto", output_language: "Korean",
  checkpoint_enabled: false, clear_checkpoints: false,
};
const otherInput: TradingAgentsCreateRunRequest = { ...runInput, ticker: "000660.KS" };

/** 번호로 중복을 거르는 서버 + 화면 sendCreate 와 같은 기록 처리. 응답: "ok" | "lost"(접수 후 유실) | 상태 코드. */
function harness(storage = memoryStorage()) {
  let seq = 0;
  const created = new Set<string>();
  const store = createPendingStore(() => storage, () => `id-${++seq}`);
  const send = (payload: TradingAgentsCreateRunRequest, reply: "ok" | "lost" | number, pending?: PendingSubmit) => {
    const target = pending ?? store.pendingFor(payload, payload.ticker);
    const attempt = store.markAttempt(target);
    if (reply === "ok" || reply === "lost") created.add(target.id);
    if (reply === "ok") { store.resolve(target.id); return target.id; }
    const error = reply === "lost" ? new TypeError("Failed to fetch") : Object.assign(new Error("rejected"), { statusCode: reply });
    if (settlesOnError(error, attempt)) store.resolve(target.id);
    return target.id;
  };
  const createdFor = (ids: string[]) => [...new Set(ids)].filter((id) => created.has(id)).length;
  return { store, send, created, createdFor, storage };
}

test("F4-1 A 유실 → B 제출 → A 재시도: A 는 같은 번호, 생성 1건", () => {
  const h = harness();
  const a1 = h.send(runInput, "lost");
  h.send(otherInput, "ok");
  const a2 = h.send(runInput, "ok");
  assert.equal(a2, a1);
  assert.equal(h.createdFor([a1, a2]), 1);
});

test("F4-2 재전송 401 → 인증 수정 후 재시도: 기록 유지, 같은 번호, 생성 1건", () => {
  const h = harness();
  const a1 = h.send(runInput, "lost");
  const a2 = h.send(runInput, 401);
  assert.equal(h.store.list().length, 1, "재전송 거절은 확정이 아니다");
  const a3 = h.send(runInput, "ok");
  assert.deepEqual([a2, a3], [a1, a1]);
  assert.equal(h.createdFor([a1]), 1);
});

test("F4-3 알림 닫기(기록 그대로) → 같은 입력 시작: 같은 번호, 생성 1건", () => {
  const h = harness();
  const a1 = h.send(runInput, "lost");
  // 알림 닫기는 화면 상태만 바꾸고 기록을 건드리지 않는다.
  const a2 = h.send(runInput, "ok");
  assert.equal(a2, a1);
  assert.equal(h.store.list().length, 0);
});

test("F4-4 세션 저장 실패 → 같은 화면 재시도: 메모리 기록으로 같은 번호, 생성 1건 / 재마운트는 저장소 사본으로 같은 번호", () => {
  const failing = harness(memoryStorage(true));
  const a1 = failing.send(runInput, "lost");
  const a2 = failing.send(runInput, "ok");
  assert.equal(a2, a1);
  assert.equal(failing.createdFor([a1]), 1);
  const storage = memoryStorage();
  const first = harness(storage);
  const b1 = first.send(runInput, "lost");
  const remounted = createPendingStore(() => storage, () => "new-id");
  assert.equal(remounted.pendingFor(runInput, "x").id, b1);
});

test("F4-5 (정상 대조) 최초 전송 422 → 새 번호로 재시도해 생성 1건", () => {
  const h = harness();
  const a1 = h.send(runInput, 422);
  assert.equal(h.store.list().length, 0, "최초 전송의 검증 거절은 확정");
  const a2 = h.send(runInput, "ok");
  assert.notEqual(a2, a1);
  assert.equal(h.createdFor([a1, a2]), 1);
  assert.equal(settlesOnError(Object.assign(new Error("x"), { statusCode: 422 }), 2), false, "재전송의 422 는 확정 아님");
  assert.equal(settlesOnError(Object.assign(new Error("x"), { statusCode: 401 }), 1), false);
});

test("F5-1 분석가 순서·중복만 다른 같은 선택은 같은 요청 번호, 다른 선택은 새 번호", () => {
  const h = harness();
  const a1 = h.send({ ...runInput, analysts: ["market", "news"] }, "lost");
  const a2 = h.send({ ...runInput, analysts: ["news", "market", "news"] }, "ok");
  assert.equal(a2, a1);
  assert.equal(h.createdFor([a1, a2]), 1);
  const b1 = h.send({ ...runInput, analysts: ["market"] }, "ok");
  assert.notEqual(b1, a1, "(정상 대조) 다른 선택은 다른 분석");
});

test("F5-2 A 저장 → B 저장 실패 → A 성공 확정: A 기록은 되살아나지 않고, 다음 A 는 새 번호", () => {
  const storage = memoryStorage();
  const h = harness(storage);
  const a1 = h.send(runInput, "lost");
  storage.failWrites = true;
  h.send(otherInput, "lost");
  h.send(runInput, "ok");
  assert.deepEqual(h.store.list().map((record) => record.key.includes("000660")), [true], "미확정 B 만 남는다");
  const a2 = h.store.pendingFor(runInput, "A").id;
  assert.notEqual(a2, a1);
  const reloaded = createPendingStore(() => storage, () => "after-reload");
  assert.equal(reloaded.find(runInput), null, "새로 고침 뒤에도 확정된 A 가 되살아나지 않는다");
  // 저장소 지우기까지 실패해도 같은 화면에서는 메모리의 확정 결과가 우선한다.
  const stuck = memoryStorage();
  const s2 = harness(stuck);
  s2.send(runInput, "lost");
  stuck.failWrites = true;
  stuck.removeItem = () => { throw new Error("SecurityError"); };
  s2.send(runInput, "ok");
  assert.equal(s2.store.find(runInput), null);
});

test("F5-3 재전송 확인 문구 — 서버 중복 방지 기간(24시간) 안·밖을 구분", () => {
  let clock = Date.UTC(2026, 9, 21, 0, 0, 0);
  const store = createPendingStore(() => memoryStorage(), () => "id-1", () => clock);
  const pending = store.pendingFor(runInput, "삼성전자 (005930)");
  store.markAttempt(pending);
  clock += 2 * 60 * 60 * 1000;
  store.markAttempt(pending);
  const record = store.find(runInput)!;
  assert.equal(record.firstSentAt, Date.UTC(2026, 9, 21, 0, 0, 0), "최초 전송 시각은 재전송에도 유지");
  assert.match(resendConfirmText(record, clock), /처음 보낸 지 2시간.*새로 만들지 않습니다/);
  assert.match(resendConfirmText(record, record.firstSentAt! + 25 * 60 * 60 * 1000), /새 분석으로 실행되어/);
  assert.doesNotMatch(resendConfirmText(record, record.firstSentAt! + 25 * 60 * 60 * 1000), /새로 만들지 않습니다/);
  assert.match(resendConfirmText({ ...record, firstSentAt: undefined }, clock), /새 분석으로 실행되어/);
});
