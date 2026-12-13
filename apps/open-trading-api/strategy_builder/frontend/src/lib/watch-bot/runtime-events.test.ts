import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import type { StrategyInfo } from "@/types/signal";
import {
  GRAPH_TRIGGER_DEFINITIONS,
  LIVE_ONLY_SIMULATION_BLOCK_REASON,
} from "@/lib/builder/runtimeSupport";
import { watchBotStrategyTriggers } from "@/lib/watch-bot-strategy";
import { buildWatchBotJobRequest } from "@/lib/watch-bot/job-payload";
import { buildInitialFormState } from "@/components/board/watch-bot/useWatchBotJobFormState";
import {
  watchBotEventSourceDescriptions,
  watchBotDaytimeMinuteNotice,
  watchBotMinuteInputNotice,
  eventSourceDisplayName,
  watchBotFillOnlyDeadStart,
  watchBotMarketForStocks,
  watchBotPersistedSessionBlockReason,
  watchBotRuntimeBlockReasons,
} from "./runtime-events";

test("유계 사건 큐 진단은 사용자 이름으로 표시한다", () => {
  assert.equal(eventSourceDisplayName("runtime-event-queue"), "사건 처리 큐");
});

test("워치봇은 전략의 모든 entrypoint를 선언 순서 계약으로 보여준다", () => {
  const strategy = {
    id: "multi",
    name: "다중 사건",
    description: "",
    category: "custom",
    params: [],
    graph_summary: {
      entry_trigger: "bar_close",
      entry_triggers: ["bar_close", "order_fill", "position_closed"],
    },
  } satisfies StrategyInfo;
  assert.deepEqual(
    watchBotStrategyTriggers(strategy).map((definition) => definition.value),
    ["bar_close", "order_fill", "position_closed"],
  );
});

test("시장과 세션 어휘를 섞거나 세션을 비우면 모든 트리거 실행을 막는다", () => {
  assert.equal(
    watchBotMarketForStocks([
      { code: "005930", name: "삼성전자" },
      { code: "AAPL", name: "Apple", exchange: "NASDAQ" },
    ]),
    "mixed",
  );
  const reasons = watchBotRuntimeBlockReasons({
    kind: "live-order",
    triggers: ["quote_tick"],
    provider: "kis",
    market: "kr",
    marketSession: "premarket",
    configuredProviders: ["kis", "ls"],
    fillKind: "native",
  });
  assert.ok(reasons.some((reason) => reason.includes("시장과 맞지 않습니다")));

  for (const trigger of ["bar_close", "session_open", "session_close"] as const) {
    const missingSessionReasons = watchBotRuntimeBlockReasons({
      kind: "dry-run",
      triggers: [trigger],
      provider: "kis",
      market: "kr",
      marketSession: "",
      configuredProviders: ["kis", "ls"],
      fillKind: "native",
    });
    assert.ok(
      missingSessionReasons.some((reason) => reason.includes("대상 세션이 없어")),
      trigger,
    );
  }

  assert.ok(
    watchBotRuntimeBlockReasons({
      kind: "live-order",
      triggers: ["quote_tick"],
      provider: "kis",
      market: "kr",
      marketSession: "",
      configuredProviders: ["kis", "ls"],
      fillKind: "native",
    }).some((reason) => reason.includes("대상 세션이 없어")),
  );

  assert.equal(
    watchBotRuntimeBlockReasons({
      kind: "dry-run",
      triggers: ["bar_close"],
      provider: "kis",
      market: "kr",
      marketSession: "UN",
      configuredProviders: ["kis", "ls"],
      fillKind: "native",
    }).length,
    0,
  );
});

test("dry-run 라이브 사건과 브로커별 자격증명 누락을 명시적으로 막는다", () => {
  assert.ok(
    watchBotRuntimeBlockReasons({
      kind: "dry-run",
      triggers: ["order_fill"],
      provider: "kis",
      market: "kr",
      marketSession: "J",
      configuredProviders: ["kis"],
      fillKind: "native",
    }).includes(LIVE_ONLY_SIMULATION_BLOCK_REASON),
  );
  assert.ok(
    watchBotRuntimeBlockReasons({
      kind: "live-order",
      triggers: ["position_closed"],
      provider: "toss",
      market: "kr",
      marketSession: "J",
      configuredProviders: ["kis", "ls"],
      fillKind: "reconciled",
    }).some((reason) => reason.includes("토스증권")),
  );
});

test("평가 시점 여섯 개는 확정 문구와 저장 순서를 유지한다", () => {
  assert.deepEqual(
    GRAPH_TRIGGER_DEFINITIONS.map(({ value, description }) => [value, description]),
    [
      ["bar_close", "완성된 봉만 사용해 평가합니다 — 선택한 시간봉이 하나 완성될 때마다 전략을 평가합니다."],
      ["quote_tick", "실시간 체결이 들어와 형성 중인 봉에 반영될 때마다 평가합니다. 짧은 시간에 몰린 체결은 봉 단위로 합쳐 평가합니다. (실전 전용)"],
      ["session_open", "정규장 개장 경계(기본 KRX 09:00)를 넘는 첫 봉에서 신규 진입을 허용합니다. 잡에서 고른 세션과는 별개의 기본 경계이며, 청산·위험관리 평가는 계속 동작합니다."],
      ["session_close", "정규장 마감 경계(기본 KRX 15:30)를 넘는 첫 봉에서 신규 진입을 허용하는 트리거입니다. 이후 진입을 계속 막아두는 장치가 아닙니다."],
      ["order_fill", "이 잡이 낸 주문의 새로운 실제 체결분을 잔고에 반영한 직후 전략을 다시 평가합니다. (실전 전용)"],
      ["position_closed", "이 잡의 매도 체결로 전략 보유 수량이 0이 되는 순간 한 번 더 평가합니다. '주문 체결'도 켜져 있으면 같은 체결에서 먼저 한 차례 평가됩니다. (실전 전용)"],
    ],
  );
});

test("fill-only 신규 잡은 dead start이고 지속 pending 재기동만 예외다", () => {
  assert.equal(
    watchBotFillOnlyDeadStart(["order_fill", "position_closed"], false),
    true,
  );
  assert.equal(watchBotFillOnlyDeadStart(["order_fill"], true), false);
  assert.equal(watchBotFillOnlyDeadStart(["bar_close", "order_fill"], false), false);
});

test("legacy 세션은 빈 값과 미상 값만 수정 요구로 분류한다", () => {
  assert.match(watchBotPersistedSessionBlockReason(null) ?? "", /다시 선택/);
  assert.match(watchBotPersistedSessionBlockReason("legacy") ?? "", /다시 선택/);
  assert.equal(watchBotPersistedSessionBlockReason("UN"), null);
  assert.equal(watchBotPersistedSessionBlockReason("regular"), null);
});

test("실제 소스 설명은 LS 시세와 토스 REST 지연을 숨기지 않는다", () => {
  const descriptions = watchBotEventSourceDescriptions(
    ["quote_tick", "order_fill", "position_closed"],
    "toss",
    "us",
    "regular",
    "reconciled",
  );
  assert.ok(descriptions.some((description) => description.includes("LS증권 실시간 시세")));
  assert.ok(descriptions.some((description) => description.includes("미체결·완료 주문 내역 확인")));
  assert.ok(descriptions.some((description) => description.includes("양수→0")));
});

test("폼이 고른 세션은 저장 payload에 같은 값으로 남는다", () => {
  const strategy = {
    id: "bar",
    name: "봉 전략",
    description: "",
    category: "custom",
    params: [],
  } satisfies StrategyInfo;
  const request = buildWatchBotJobRequest({
    kind: "live-order",
    values: {
      ...buildInitialFormState(),
      jobName: "세션 고정",
      stocks: [{ code: "005930", name: "삼성전자" }],
      marketSession: "UN",
    },
    strategy,
    params: {},
    enabled: false,
    liveConfirmed: false,
  });
  assert.equal(request.market_session, "UN");
});

test("영숫자 국내 단축코드와 명시적 미국 거래소를 구분한다", () => {
  const stock = (code: string, exchange?: string) => ({ code, name: code, exchange });
  assert.equal(watchBotMarketForStocks([stock("0068Y0")]), "kr");
  assert.equal(watchBotMarketForStocks([stock("A0008Z0")]), "kr");
  assert.equal(watchBotMarketForStocks([stock("005930"), stock("0068Y0")]), "kr");
  assert.equal(watchBotMarketForStocks([stock("0068Y0", "NASDAQ")]), "us");
  assert.equal(watchBotMarketForStocks([stock("AAPL")]), "us");
  assert.equal(watchBotMarketForStocks([stock("A12345")]), "us");
});

test("watchBotMinuteInputNotice: 미장 분봉만 세션별 고정 안내, 국장·일봉은 null", () => {
  for (const session of ["premarket", "regular", "after"]) {
    const notice = watchBotMinuteInputNotice("us", "15m", session);
    assert.ok(notice?.includes("프리·정규·애프터 시간순(주간거래 제외)"));
    assert.ok(notice?.includes("경계 교차 봉"));
  }
  const daytime = watchBotMinuteInputNotice("us", "5m", "daytime");
  assert.ok(daytime?.includes("ET 20:00~04:00"));
  assert.ok(daytime?.includes("보호 손절 복원 예외는 유지됩니다"));
  assert.equal(watchBotMinuteInputNotice("kr", "5m", "J"), null);
  assert.equal(watchBotMinuteInputNotice("us", "1d", "regular"), null);
  assert.equal(watchBotMinuteInputNotice("us", "1w", "daytime"), null);
  assert.equal(watchBotMinuteInputNotice("us", "5m", ""), null);
  assert.equal(watchBotMinuteInputNotice("mixed", "5m", "regular"), null);
});

test("watchBotDaytimeMinuteNotice: 목록·상세에는 주간거래 미장 분봉만, 같은 공용 문구", () => {
  const form = watchBotMinuteInputNotice("us", "5m", "daytime");
  assert.ok(form);
  assert.equal(watchBotDaytimeMinuteNotice("daytime", "5m"), form);
  assert.equal(watchBotDaytimeMinuteNotice("daytime", "15m"), watchBotMinuteInputNotice("us", "15m", "daytime"));
  for (const session of ["premarket", "regular", "after", "J", "NX", "UN", "", null, undefined]) {
    assert.equal(watchBotDaytimeMinuteNotice(session, "5m"), null, String(session));
  }
  for (const timeframe of ["1d", "1w", "1mo", "", null, undefined]) {
    assert.equal(watchBotDaytimeMinuteNotice("daytime", timeframe), null, String(timeframe));
  }
});
