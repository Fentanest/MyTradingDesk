// 신 워치봇 잡 폼 순수 함수 테스트 — §4-6 상호의존 검증 3종 + 요약/diff 비교 +
// config↔폼 매핑. UI 없이 node --test 로 실행된다(폼/테스트 공용 계약 고정).
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { buildWatchBotJobRequest } from "@/lib/watch-bot/job-payload";
import type { StrategyInfo } from "@/types/signal";
import type { WatchBotJobConfig } from "@/types/watch-bot";

import {
  buildInitialFormState,
  buildWatchBotStrategyDiffEntries,
  collectWatchBotJobSafetyWarnings,
  compareWatchBotJobFormValues,
  describeWatchBotEffectivePolicy,
  describeWatchBotPortfolioLimit,
  describeWatchBotVolatilityLookback,
  watchBotSizingNoticeState,
  watchBotSizingOverrideNotice,
  describeWatchBotEquityPctStopNotice,
  watchBotStrategyStopLossBasis,
  isValidHhmm,
  parseDefaultPositionLimitAmount,
  parseDefaultPositionLimitRatioPct,
  validateWatchBotJobForm,
  applyWatchBotFormPatch,
  watchBotJobConfigToFormValues,
  type WatchBotJobFormValidationInput,
} from "./useWatchBotJobFormState";

function validInput(
  overrides: Partial<WatchBotJobFormValidationInput> = {},
): WatchBotJobFormValidationInput {
  return {
    jobName: "모멘텀 워치",
    hasStrategy: true,
    stockCount: 2,
    market: "kr",
    marketSession: "J",
    buySizingBasis: "fixed_quantity",
    buySizingValue: 1,
    riskStopLossPct: 0,
    sellSizingBasis: "full",
    sellSizingValue: 0,
    allowOvernight: true,
    forceExitAtHhmm: "",
    entryAllowedAfterHhmm: "",
    entryAllowedBeforeHhmm: "",
    ...overrides,
  };
}

test("validateWatchBotJobForm: 유효한 입력은 오류가 없다", () => {
  assert.deepEqual(validateWatchBotJobForm(validInput()), {});
});

test("validateWatchBotJobForm: 필수 항목 누락 테이블", () => {
  const cases: Array<{
    name: string;
    overrides: Partial<WatchBotJobFormValidationInput>;
    expectedFields: string[];
  }> = [
    {
      name: "이름 공백",
      overrides: { jobName: "   " },
      expectedFields: ["jobName"],
    },
    {
      name: "전략 없음",
      overrides: { hasStrategy: false },
      expectedFields: ["strategy"],
    },
    {
      name: "종목 0개",
      overrides: { stockCount: 0 },
      expectedFields: ["stocks"],
    },
    {
      name: "세션 미선택",
      overrides: { marketSession: "" },
      expectedFields: ["marketSession"],
    },
    {
      name: "시장과 세션 어휘 불일치",
      overrides: { market: "kr", marketSession: "regular" },
      expectedFields: ["marketSession"],
    },
    {
      name: "리스크 사이징 + 손절/리스크 0",
      overrides: {
        buySizingBasis: "risk_per_trade_pct",
        buySizingValue: 0,
        riskStopLossPct: 0,
      },
      expectedFields: ["buySizingValue", "riskStopLossPct"],
    },
    {
      name: "SELL 고정 0주",
      overrides: { sellSizingBasis: "fixed_quantity", sellSizingValue: 0 },
      expectedFields: ["sellSizingValue"],
    },
    {
      name: "HH:MM 형식 위반",
      overrides: { entryAllowedAfterHhmm: "9:05" },
      expectedFields: ["entryAllowedAfterHhmm"],
    },
    {
      name: "진입 창 순서 역전",
      overrides: {
        entryAllowedAfterHhmm: "10:00",
        entryAllowedBeforeHhmm: "09:00",
      },
      expectedFields: ["entryWindow"],
    },
  ];
  for (const { name, overrides, expectedFields } of cases) {
    const errors = validateWatchBotJobForm(validInput(overrides));
    assert.deepEqual(
      Object.keys(errors).sort(),
      [...expectedFields].sort(),
      name,
    );
  }
});

test("validateWatchBotJobForm: 검증이 생략·통과되는 경계", () => {
  // 이름 필드가 없는 폼(showJobName=false)은 jobName undefined 로 검증 생략
  assert.deepEqual(
    validateWatchBotJobForm(validInput({ jobName: undefined })),
    {},
  );
  // 리스크 사이징이라도 두 값이 모두 양수면 통과
  assert.deepEqual(
    validateWatchBotJobForm(
      validInput({
        buySizingBasis: "risk_per_trade_pct",
        buySizingValue: 0.5,
        riskStopLossPct: 2,
      }),
    ),
    {},
  );
  // SELL 보유 비율 0 은(고정 주수와 달리) 차단하지 않는다 — 기존 저장값 호환
  assert.deepEqual(
    validateWatchBotJobForm(
      validInput({ sellSizingBasis: "holding_pct", sellSizingValue: 0 }),
    ),
    {},
  );
  // 오버나잇 금지 + 유효한 강제 청산 시각 → 통과
  assert.deepEqual(
    validateWatchBotJobForm(
      validInput({ allowOvernight: false, forceExitAtHhmm: "15:10" }),
    ),
    {},
  );
  // N4: 서버와 같이 끝점 포함 — 진입 시작=마감은 허용한다
  assert.deepEqual(
    validateWatchBotJobForm(
      validInput({ entryAllowedAfterHhmm: "09:00", entryAllowedBeforeHhmm: "09:00" }),
    ),
    {},
  );
  // UI-F1 FALSE_WITH_YAML_CLOCK: 오버나잇 금지 확정 + 빈 강제 청산 칸은 YAML 시각
  // 상속이 가능하므로 화면은 막지 않는다(유효 시각 없음 거부는 서버 N1)
  assert.deepEqual(
    validateWatchBotJobForm(validInput({ allowOvernight: false, forceExitAtHhmm: "" })),
    {},
  );
  // 오버나잇 「전략 기본값 따름」(null)은 강제 청산 시각을 요구하지 않는다(서버가 해석)
  assert.deepEqual(
    validateWatchBotJobForm(validInput({ allowOvernight: null, forceExitAtHhmm: "" })),
    {},
  );
  // 진입 창은 한쪽만 입력하면 순서 검증을 하지 않는다
  assert.deepEqual(
    validateWatchBotJobForm(validInput({ entryAllowedAfterHhmm: "10:00" })),
    {},
  );
});

test("isValidHhmm: 경계값", () => {
  assert.equal(isValidHhmm("00:00"), true);
  assert.equal(isValidHhmm("09:05"), true);
  assert.equal(isValidHhmm("23:59"), true);
  assert.equal(isValidHhmm("24:00"), false);
  assert.equal(isValidHhmm("12:60"), false);
  assert.equal(isValidHhmm("9:05"), false);
  assert.equal(isValidHhmm("0905"), false);
  assert.equal(isValidHhmm(""), false);
});

test("compareWatchBotJobFormValues: 동일 값이면 빈 diff, 변경 필드만 반환", () => {
  const base = buildInitialFormState();
  assert.deepEqual(compareWatchBotJobFormValues(base, base), []);

  const changed = {
    ...base,
    positionLimitAmount: 1_000_000,
    allowOvernight: false,
    forceExitAtHhmm: "15:10",
  };
  const diff = compareWatchBotJobFormValues(base, changed);
  const keys = diff.map((entry) => entry.key);
  assert.ok(keys.includes("positionLimitAmount"));
  assert.ok(keys.includes("allowOvernight"));
  assert.ok(keys.includes("forceExitAtHhmm"));
  assert.equal(keys.includes("jobName"), false);
  for (const entry of diff) {
    assert.notEqual(entry.before, entry.after, entry.key);
  }
});

test("compareWatchBotJobFormValues: 포맷이 같아도 종목 구성이 다르면 '(구성 변경)'", () => {
  const base = buildInitialFormState();
  const reference = {
    ...base,
    stocks: [
      { code: "005930", name: "삼성전자", position_limit_amount: 100_000 },
      { code: "000660", name: "SK하이닉스", position_limit_amount: null },
    ],
  };
  const current = {
    ...base,
    stocks: [
      { code: "005930", name: "삼성전자", position_limit_amount: 200_000 },
      { code: "000660", name: "SK하이닉스", position_limit_amount: null },
    ],
  };
  const diff = compareWatchBotJobFormValues(reference, current);
  assert.equal(diff.length, 1);
  assert.equal(diff[0].key, "stocks");
  assert.ok(diff[0].after.includes("구성 변경"));
});

test("buildInitialFormState: 워크스페이스 기본값 옵션이 초기값에 반영된다", () => {
  const state = buildInitialFormState({
    defaultPositionLimitBasis: "purchase",
    defaultPaperStartingCash: 50_000_000,
  });
  assert.equal(state.positionLimitBasis, "purchase");
  assert.equal(state.paperStartingCash, 50_000_000);
  // 같은 옵션으로 만든 기준선과 비교하면 미변경 항목이 diff 에 잡히지 않는다
  assert.deepEqual(
    compareWatchBotJobFormValues(
      buildInitialFormState({ defaultPositionLimitBasis: "purchase" }),
      buildInitialFormState({ defaultPositionLimitBasis: "purchase" }),
    ),
    [],
  );
});

test("buildInitialFormState: 안전 기본값 — 서킷 4종, 체결 비용은 미입력(공식 기본 요율)", () => {
  const state = buildInitialFormState();
  // 서킷브레이커 (0=비활성 의미는 유지 — 사용자가 언제든 0으로 끌 수 있다)
  assert.equal(state.dailyLossLimitPct, 3);
  assert.equal(state.maxDrawdownLimitPct, 10);
  assert.equal(state.consecutiveLossLimit, 5);
  assert.equal(state.maxConcurrentPositions, 10);
  // 체결 비용: 고정값 대신 미입력(null) → 서버가 증권사·시장·종목별 공식 기본 요율 적용,
  // 슬리피지는 사용자 입력 때만(10/22 결정 2).
  assert.equal(state.commissionRatePct, null);
  assert.equal(state.taxRatePct, null);
  assert.equal(state.slippageRatePct, null);
  assert.equal(state.krxFeeBps, null);
  assert.equal(state.nxtFeeBps, null);
  // 전략 의존 항목(오버나잇·진입 크기)은 「전략 기본값 따름」으로 시작한다
  assert.equal(state.allowOvernight, null);
  assert.equal(state.buySizingFollowsStrategy, true);
  assert.equal(state.orderPriceType, "market");
});

test("collectWatchBotJobSafetyWarnings: 기본값 전체는 경고 0건", () => {
  // 새 안전 기본값이 서킷·비용 경고를 스스로 해소하는지 자체 검증.
  const warnings = collectWatchBotJobSafetyWarnings(buildInitialFormState(), {
    dryRun: true,
  });
  assert.deepEqual(warnings, []);
});

test("collectWatchBotJobSafetyWarnings: 서킷 전부 0 → 서킷 경고", () => {
  const values = {
    ...buildInitialFormState(),
    dailyLossLimitPct: 0,
    maxDrawdownLimitPct: 0,
    consecutiveLossLimit: 0,
    maxConcurrentPositions: 0,
  };
  const warnings = collectWatchBotJobSafetyWarnings(values, {
    dryRun: true,
  });
  assert.deepEqual(
    warnings.map((warning) => warning.key),
    ["circuitBreakersAllOff"],
  );
  // 하나라도 켜져 있으면 서킷 경고는 사라진다
  assert.deepEqual(
    collectWatchBotJobSafetyWarnings(
      { ...values, dailyLossLimitPct: 3 },
      { dryRun: true },
    ),
    [],
  );
});

test("collectWatchBotJobSafetyWarnings: 체결 비용 0%는 dry-run 에서만 경고", () => {
  const values = {
    ...buildInitialFormState(),
    commissionRatePct: 0,
    taxRatePct: 0,
    slippageRatePct: 0,
  };
  const dryRunWarnings = collectWatchBotJobSafetyWarnings(values, {
    dryRun: true,
  });
  assert.deepEqual(
    dryRunWarnings.map((warning) => warning.key),
    ["zeroExecutionCosts"],
  );
  // live 워크스페이스는 실체결 비용이 실제로 발생하므로 이 경고를 내지 않는다
  assert.deepEqual(
    collectWatchBotJobSafetyWarnings(values, {
      dryRun: false,
    }),
    [],
  );
});

test("collectWatchBotJobSafetyWarnings: 분봉+오버나잇+강제청산 없음 → 갭 리스크 경고", () => {
  const base = buildInitialFormState();
  const minuteOvernight = {
    ...base,
    signalTimeframe: "5m" as const,
    allowOvernight: true,
    forceExitAtHhmm: "",
  };
  assert.deepEqual(
    collectWatchBotJobSafetyWarnings(minuteOvernight, {
      dryRun: true,
    }).map((warning) => warning.key),
    ["minuteOvernightNoForceExit"],
  );
  // 강제 청산 시각이 있으면 경고 없음
  assert.deepEqual(
    collectWatchBotJobSafetyWarnings(
      { ...minuteOvernight, forceExitAtHhmm: "15:10" },
      { dryRun: true },
    ),
    [],
  );
  // 일봉(1d)·주봉(1w)은 분봉 계열이 아니므로 경고 없음
  assert.deepEqual(
    collectWatchBotJobSafetyWarnings(
      { ...minuteOvernight, signalTimeframe: "1d" },
      { dryRun: true },
    ),
    [],
  );
  assert.deepEqual(
    collectWatchBotJobSafetyWarnings(
      { ...minuteOvernight, signalTimeframe: "1w" },
      { dryRun: true },
    ),
    [],
  );
});

function makeConfig(
  overrides: Partial<WatchBotJobConfig> = {},
): WatchBotJobConfig {
  return {
    id: "job-1",
    name: "모멘텀 워치",
    strategy_id: "sma_cross",
    strategy_name: "SMA 크로스",
    strategy_kind: "strategy",
    params: { fast: 5, slow: 20 },
    stocks: [{ code: "005930", name: "삼성전자" }],
    interval_seconds: 300,
    quantity_per_trade: 3,
    buy_sizing_basis: "fixed_quantity",
    buy_sizing_value: 0,
    risk_stop_loss_pct: null,
    signal_timeframe: "1d",
    position_limit_basis: "evaluation",
    paper_starting_cash: 100_000_000,
    dry_run: true,
    auto_sell: true,
    enabled: false,
    cooldown_seconds: 600,
    entry_allowed_after_hhmm: null,
    allow_overnight: true,
    created_at: "2026-07-26T00:00:00Z",
    updated_at: "2026-07-26T00:00:00Z",
    ...overrides,
  };
}

test("watchBotJobConfigToFormValues: nullable → 폼 기본값 매핑", () => {
  const values = watchBotJobConfigToFormValues(makeConfig());
  assert.equal(values.jobName, "모멘텀 워치");
  // buy_sizing_value 가 0/미설정이면 quantity_per_trade 로 폴백
  assert.equal(values.buySizingValue, 3);
  assert.equal(values.riskStopLossPct, 0);
  assert.equal(values.sellSizingBasis, "full");
  assert.equal(values.entryAllowedAfterHhmm, "");
  assert.equal(values.orderPriceType, "market");
  assert.equal(values.limitSlippageCapPct, 0.5);
  assert.equal(values.allowOvernight, true);
  assert.equal(values.marketSession, "");
});

test("watchBotJobConfigToFormValues: 명시 세션은 편집 중 그대로 복원한다", () => {
  const values = watchBotJobConfigToFormValues(makeConfig({ market_session: "UN" }));
  assert.equal(values.marketSession, "UN");
});

test("watchBotJobConfigToFormValues → compare: 미변경 hydration 은 diff 없음", () => {
  const config = makeConfig();
  const baseline = watchBotJobConfigToFormValues(config);
  const current = watchBotJobConfigToFormValues(config);
  assert.deepEqual(compareWatchBotJobFormValues(baseline, current), []);
});

test("buildWatchBotStrategyDiffEntries: 전략 교체는 전략 행 하나만", () => {
  const diff = buildWatchBotStrategyDiffEntries({
    baselineStrategyId: "sma_cross",
    baselineStrategyName: "SMA 크로스",
    baselineParams: { fast: 5 },
    currentStrategyId: "rsi_revert",
    currentStrategyName: "RSI 리버전",
    currentParams: { period: 14 },
  });
  assert.equal(diff.length, 1);
  assert.equal(diff[0].key, "strategy");
  assert.equal(diff[0].before, "SMA 크로스");
  assert.equal(diff[0].after, "RSI 리버전");
});

test("buildWatchBotStrategyDiffEntries: 같은 전략 파라미터 변경만 잡는다", () => {
  const same = buildWatchBotStrategyDiffEntries({
    baselineStrategyId: "sma_cross",
    baselineStrategyName: "SMA 크로스",
    baselineParams: { fast: 5, slow: 20, note: "문자열은 비교 제외" },
    currentStrategyId: "sma_cross",
    currentStrategyName: "SMA 크로스",
    currentParams: { fast: 5, slow: 20 },
  });
  assert.deepEqual(same, []);

  const changed = buildWatchBotStrategyDiffEntries({
    baselineStrategyId: "sma_cross",
    baselineStrategyName: "SMA 크로스",
    baselineParams: { fast: 5, slow: 20 },
    currentStrategyId: "sma_cross",
    currentStrategyName: "SMA 크로스",
    currentParams: { fast: 7, slow: 20 },
  });
  assert.equal(changed.length, 1);
  assert.equal(changed[0].key, "strategyParams");
  assert.ok(changed[0].before.includes("fast=5"));
  assert.ok(changed[0].after.includes("fast=7"));
  assert.equal(changed[0].before.includes("slow"), false);
});

test("buildWatchBotStrategyDiffEntries: 변경 5건 이상은 '외 N건'으로 축약", () => {
  const diff = buildWatchBotStrategyDiffEntries({
    baselineStrategyId: "s",
    baselineStrategyName: "s",
    baselineParams: { a: 1, b: 1, c: 1, d: 1, e: 1, f: 1 },
    currentStrategyId: "s",
    currentStrategyName: "s",
    currentParams: { a: 2, b: 2, c: 2, d: 2, e: 2, f: 2 },
  });
  assert.equal(diff.length, 1);
  assert.ok(diff[0].after.includes("외 2건"));
});

// SPL-S8-UI(U34): 「전략 기본값 따름」= 키 누락, 확정 0/false 는 그대로 전송.
const S8UI_STRATEGY: StrategyInfo = {
  id: "sma_cross",
  name: "SMA 크로스",
  description: "",
  category: "trend",
  params: [],
};
const S8UI_POLICY_KEYS = [
  "quantity_per_trade",
  "buy_sizing_basis",
  "buy_sizing_value",
  "allow_overnight",
] as const;

function s8uiRequest(values: ReturnType<typeof buildInitialFormState>) {
  return buildWatchBotJobRequest({
    kind: "dry-run",
    values,
    strategy: S8UI_STRATEGY,
    params: {},
    enabled: false,
    liveConfirmed: false,
  }) as unknown as Record<string, unknown>;
}

test("국장 종목 VI 옵션과 이관 안내를 저장과 편집으로 전달한다", () => {
  const serialize = (values: ReturnType<typeof buildInitialFormState>) =>
    JSON.parse(JSON.stringify(buildWatchBotJobRequest({
      kind: "live-order",
      values,
      strategy: S8UI_STRATEGY,
      params: {},
      enabled: false,
      liveConfirmed: false,
    })));
  const defaults = buildInitialFormState();
  assert.equal(serialize(defaults).block_buy_on_vi, false);
  assert.equal(watchBotJobConfigToFormValues(makeConfig()).blockBuyOnVi, false);
  const request = serialize({ ...defaults, blockBuyOnVi: true });
  assert.equal(request.block_buy_on_vi, true);
  const loaded = watchBotJobConfigToFormValues(makeConfig({
    block_buy_on_vi: request.block_buy_on_vi,
    vi_block_migrated_from_market_halt: true,
  }));
  assert.equal(loaded.blockBuyOnVi, true);
  assert.equal(loaded.viBlockMigratedFromMarketHalt, true);
  assert.equal("vi_block_migrated_from_market_halt" in serialize(loaded), false);
  assert.equal("block_buy_on_market_halt" in serialize(loaded), false);
  assert.equal(serialize({ ...loaded, jobName: "다른 이름" }).block_buy_on_vi, true);
  assert.equal(serialize({ ...loaded, blockBuyOnVi: false }).block_buy_on_vi, false);
});

test("SPL-S8-UI: 새 작업 기본은 진입 크기·오버나잇 키를 보내지 않는다", () => {
  const request = s8uiRequest(buildInitialFormState());
  for (const key of S8UI_POLICY_KEYS) {
    assert.equal(key in request, false, key);
  }
  assert.equal(request.risk_stop_loss_pct, null);
});

test("SPL-S8-UI: 편집 시 저장된 누락을 보존한다", () => {
  const config = makeConfig({
    quantity_per_trade: undefined,
    buy_sizing_basis: undefined,
    buy_sizing_value: undefined,
    allow_overnight: undefined,
  });
  const values = watchBotJobConfigToFormValues(config);
  assert.equal(values.buySizingFollowsStrategy, true);
  assert.equal(values.allowOvernight, null);
  const request = s8uiRequest(values);
  for (const key of S8UI_POLICY_KEYS) {
    assert.equal(key in request, false, key);
  }
});

test("SPL-S8-UI: 사용자가 정한 0/false 는 확정값으로 함께 보낸다", () => {
  const values = {
    ...buildInitialFormState(),
    buySizingFollowsStrategy: false,
    buySizingBasis: "available_cash_pct" as const,
    buySizingValue: 0,
    allowOvernight: false,
    forceExitAtHhmm: "15:15",
  };
  const request = s8uiRequest(values);
  assert.equal(request.buy_sizing_basis, "available_cash_pct");
  assert.equal(request.buy_sizing_value, 0);
  assert.equal(request.quantity_per_trade, 1);
  assert.equal(request.allow_overnight, false);
  // 저장된 확정 0% 는 편집 hydration 에서 수량으로 바뀌지 않는다
  const hydrated = watchBotJobConfigToFormValues(
    makeConfig({ buy_sizing_basis: "available_cash_pct", buy_sizing_value: 0, allow_overnight: false }),
  );
  assert.equal(hydrated.buySizingFollowsStrategy, false);
  assert.equal(hydrated.buySizingValue, 0);
  assert.equal(hydrated.allowOvernight, false);
});

test("SPL-S8-UI: 서버 유효 정책의 값만 표시하고 내부 출처는 숨긴다", () => {
  const text = describeWatchBotEffectivePolicy({
    allow_overnight: false,
    entry_allowed_after_hhmm: "09:05",
    entry_allowed_before_hhmm: "15:00",
    force_exit_at_hhmm: "15:15",
    buy_sizing_basis: "equity_pct",
    buy_sizing_value: 5,
    sources: {
      allow_overnight: "watch_bot",
      entry_allowed_after_hhmm: "request",
      entry_allowed_before_hhmm: "watch_bot",
      force_exit_at_hhmm: "watch_bot",
      buy_sizing: "position_sizing",
    },
  });
  assert.ok(text);
  assert.equal(text.overnight, "허용 안 함");
  assert.equal(text.sizing, "총자산 5%");
  assert.equal(text.forceExit, "15:15");
  assert.equal(
    text.entryWindow,
    "09:05 ~ 15:00",
  );
  assert.equal(
    describeWatchBotEffectivePolicy({ allow_overnight: true, sources: {}, error: "RISK_POLICY_UNRESOLVED: x" }),
    null,
  );
});

test("SPL-S8-UI-F1 fixed_pair: 수량 누락·basis+값 7 저장본은 재저장해도 7주", () => {
  const config = makeConfig({
    quantity_per_trade: undefined,
    buy_sizing_basis: "fixed_quantity",
    buy_sizing_value: 7,
  });
  const values = watchBotJobConfigToFormValues(config);
  assert.equal(values.buySizingFollowsStrategy, false);
  assert.equal(values.buySizingNeedsChoice, false);
  assert.equal(values.quantityPerTrade, 7);
  const request = s8uiRequest(values);
  assert.equal(request.buy_sizing_basis, "fixed_quantity");
  assert.equal(request.buy_sizing_value, 7);
  assert.equal(request.quantity_per_trade, 7);
});

test("SPL-S8-UI-F1 same_basis_partial: 부분 지정 저장본은 채우지 않고 선택을 요구한다", () => {
  const values = watchBotJobConfigToFormValues(
    makeConfig({
      quantity_per_trade: undefined,
      buy_sizing_basis: "available_cash_pct",
      buy_sizing_value: undefined,
    }),
  );
  assert.equal(values.buySizingFollowsStrategy, false);
  assert.equal(values.buySizingNeedsChoice, true);
  const errors = validateWatchBotJobForm(
    validInput({
      buySizingNeedsChoice: true,
      buySizingBasis: values.buySizingBasis,
      buySizingValue: values.buySizingValue,
    }),
  );
  assert.deepEqual(Object.keys(errors), ["buySizingValue"]);
  // 「전략 기본값 따름」을 고르면 오류 없이 세 키를 함께 뺀다
  assert.deepEqual(
    validateWatchBotJobForm(
      validInput({ buySizingNeedsChoice: true, buySizingFollowsStrategy: true }),
    ),
    {},
  );
});

test("WTS #10: 기본 투자 상한 env 파서는 강화 방향으로만 정규화한다", () => {
  // 금액: 양수만 적용, 소수점은 내림(상한을 낮추는 방향), u64 범위로 제한.
  assert.equal(parseDefaultPositionLimitAmount("1000000"), 1_000_000);
  assert.equal(parseDefaultPositionLimitAmount("1234.9"), 1234);
  assert.equal(parseDefaultPositionLimitAmount("1e30"), Number.MAX_SAFE_INTEGER);
  // 0·빈값·공백·음수·비유한은 무제한(0) — 상한을 풀지 않는다.
  for (const raw of ["0", "", "   ", "-500", "NaN", "Infinity"]) {
    assert.equal(parseDefaultPositionLimitAmount(raw), 0, raw);
  }
  // fallback 자체가 음수/비유한이면 0 으로 방어한다.
  assert.equal(parseDefaultPositionLimitAmount("x", -1), 0);
  assert.equal(parseDefaultPositionLimitAmount(undefined, Number.NaN), 0);

  // 비율: 100 초과 입력은 0(무제한)으로 풀리지 않고 100 상한으로 유지한다.
  assert.equal(parseDefaultPositionLimitRatioPct("12.5"), 12.5);
  assert.equal(parseDefaultPositionLimitRatioPct("100"), 100);
  assert.equal(parseDefaultPositionLimitRatioPct("150"), 100);
  for (const raw of ["0", "", "   ", "-3", "NaN", "Infinity"]) {
    assert.equal(parseDefaultPositionLimitRatioPct(raw), 0, raw);
  }
  assert.equal(parseDefaultPositionLimitRatioPct("x", 150), 100);
});

test("WTS #10: 새 잡 초기값은 env 상한을 반영하고, 0 으로 풀면 변경으로 노출한다", () => {
  const defaults = {
    defaultPositionLimitAmount: 2_000_000,
    defaultPositionLimitRatioPct: 10,
  };
  const state = buildInitialFormState(defaults);
  assert.equal(state.positionLimitAmount, 2_000_000);
  assert.equal(state.positionLimitRatioPct, 10);
  // 같은 env 기준선과 비교하면 미변경 항목이 diff 에 잡히지 않는다.
  assert.deepEqual(
    compareWatchBotJobFormValues(buildInitialFormState(defaults), state),
    [],
  );
  // 사용자가 0(무제한)으로 풀면 기본값 대비 변경으로 드러난다.
  const diff = compareWatchBotJobFormValues(state, {
    ...state,
    positionLimitAmount: 0,
    positionLimitRatioPct: 0,
  }).map((entry) => entry.key);
  assert.deepEqual(diff.sort(), ["positionLimitAmount", "positionLimitRatioPct"]);
  // 옵션으로 들어온 값도 같은 안전 정규화를 거친다.
  const unsafe = buildInitialFormState({
    defaultPositionLimitAmount: -1,
    defaultPositionLimitRatioPct: 150,
  });
  assert.equal(unsafe.positionLimitAmount, 0);
  assert.equal(unsafe.positionLimitRatioPct, 100);
});

test("WTS #10: 저장된 기존 잡의 더 낮은 상한은 env 기본값이 덮지 않는다", () => {
  const values = watchBotJobConfigToFormValues(
    makeConfig({ position_limit_amount: 500_000, position_limit_ratio_pct: 5 }),
  );
  assert.equal(values.positionLimitAmount, 500_000);
  assert.equal(values.positionLimitRatioPct, 5);
  // env 기본값(2,000,000/10%) 기준선과 비교해도 저장값이 그대로 유지된다.
  const baseline = buildInitialFormState({
    defaultPositionLimitAmount: 2_000_000,
    defaultPositionLimitRatioPct: 10,
  });
  const diff = compareWatchBotJobFormValues(baseline, values).map(
    (entry) => entry.key,
  );
  assert.ok(diff.includes("positionLimitAmount"));
  assert.ok(diff.includes("positionLimitRatioPct"));
});

test("AU-W-COST: 미입력 비용은 null 로 보내고, 사용자가 넣은 0 은 편집·전송에서 0 으로 남는다", () => {
  const fresh = s8uiRequest(buildInitialFormState()) as Record<string, unknown> & {
    execution_policy: Record<string, unknown>;
  };
  assert.deepEqual(
    [fresh.commission_rate_pct, fresh.tax_rate_pct, fresh.slippage_rate_pct, fresh.execution_policy.krx_fee_bps, fresh.execution_policy.nxt_fee_bps],
    [null, null, null, null, null],
  );
  const hydrated = watchBotJobConfigToFormValues(
    makeConfig({ commission_rate_pct: 0, tax_rate_pct: 0, slippage_rate_pct: null }),
  );
  assert.deepEqual([hydrated.commissionRatePct, hydrated.taxRatePct, hydrated.slippageRatePct], [0, 0, null]);
  const request = s8uiRequest(hydrated);
  assert.deepEqual([request.commission_rate_pct, request.tax_rate_pct, request.slippage_rate_pct], [0, 0, null]);
});

test("D513: 미장 일봉 신호 시점 기본값·기존 잡 복원·payload", () => {
  assert.equal(buildInitialFormState().usDailySignalTiming, "after_settlement");
  assert.equal(
    watchBotJobConfigToFormValues(makeConfig()).usDailySignalTiming,
    "after_settlement",
  );
  assert.equal(
    watchBotJobConfigToFormValues(
      makeConfig({ us_daily_signal_timing: "at_market_close" }),
    ).usDailySignalTiming,
    "at_market_close",
  );

  const strategy = S8UI_STRATEGY;
  const us = buildWatchBotJobRequest({
    kind: "dry-run",
    values: {
      ...buildInitialFormState(),
      jobName: "미장 일봉",
      stocks: [{ code: "AAPL", name: "Apple" }],
      marketSession: "regular",
      usDailySignalTiming: "at_market_close",
    },
    strategy,
    params: {},
    enabled: false,
    liveConfirmed: false,
  });
  assert.equal(us.us_daily_signal_timing, "at_market_close");

  const kr = buildWatchBotJobRequest({
    kind: "dry-run",
    values: {
      ...buildInitialFormState(),
      jobName: "국장 일봉",
      stocks: [{ code: "005930", name: "삼성전자" }],
      marketSession: "J",
    },
    strategy,
    params: {},
    enabled: false,
    liveConfirmed: false,
  });
  assert.equal("us_daily_signal_timing" in kr, false);
});

test("총자본 대비(equity_pct) 손절 안내: 실계좌·모의·해당 없음", () => {
  const live = describeWatchBotEquityPctStopNotice({ strategyBasis: "equity_pct", dryRun: false });
  assert.match(live ?? "", /신규 매수를 자동 차단/);
  const paper = describeWatchBotEquityPctStopNotice({ policyBasis: "equity_pct", dryRun: true });
  assert.match(paper ?? "", /모의 계좌 총자산/);
  // 서버 유효 정책의 기준이 전략 기본값보다 우선한다(같은 전략일 때).
  assert.equal(
    describeWatchBotEquityPctStopNotice({
      policyBasis: "entry_pct",
      strategyBasis: "equity_pct",
      savedStrategyId: "s-1",
      selectedStrategyId: "s-1",
      dryRun: false,
    }),
    null,
  );
  // 기존 잡 수정 중 전략을 바꾸면 저장된 정책 대신 새로 고른 전략의 손절 기준을 따른다.
  const switchedToEquity = describeWatchBotEquityPctStopNotice({
    policyBasis: "entry_pct",
    strategyBasis: "equity_pct",
    savedStrategyId: "s-entry",
    selectedStrategyId: "s-equity",
    dryRun: false,
  });
  assert.match(switchedToEquity ?? "", /신규 매수를 자동 차단/);
  assert.equal(
    describeWatchBotEquityPctStopNotice({
      policyBasis: "equity_pct",
      strategyBasis: "entry_pct",
      savedStrategyId: "s-equity",
      selectedStrategyId: "s-entry",
      dryRun: false,
    }),
    null,
  );
  assert.equal(describeWatchBotEquityPctStopNotice({ dryRun: true }), null);
});

test("전략 손절 기준: 서버 투영값 우선, 없으면 로컬 빌더 상태의 켜진 손절", () => {
  const builder = (enabled: boolean, basis: string) =>
    ({ builder_state: { risk: { stopLoss: { enabled, percent: 2, basis } } } }) as unknown as StrategyInfo;
  assert.equal(watchBotStrategyStopLossBasis(builder(true, "equity_pct")), "equity_pct");
  assert.equal(watchBotStrategyStopLossBasis(builder(false, "equity_pct")), undefined);
  assert.equal(
    watchBotStrategyStopLossBasis({ risk_defaults: { stop_loss_basis: "entry_pct" }, ...builder(true, "equity_pct") } as unknown as StrategyInfo),
    "entry_pct",
  );
  assert.equal(watchBotStrategyStopLossBasis(null), undefined);
});

test("validateWatchBotJobForm: 50 stocks pass, 51 blocked with count and limit", () => {
  assert.equal(validateWatchBotJobForm(validInput({ stockCount: 50 })).stocks, undefined);
  const over = validateWatchBotJobForm(validInput({ stockCount: 51 })).stocks ?? "";
  assert.match(over, /최대 50종목/);
  assert.match(over, /51종목/);
});

test("U1 allow_auto_protective_exit: 기본 false, 수동 승인에서만 켜진 값이 페이로드로 간다", () => {
  const serialize = (values: ReturnType<typeof buildInitialFormState>) =>
    JSON.parse(JSON.stringify(buildWatchBotJobRequest({
      kind: "live-order",
      values,
      strategy: S8UI_STRATEGY,
      params: {},
      enabled: false,
      liveConfirmed: false,
    })));
  const defaults = buildInitialFormState();
  assert.equal(defaults.allowAutoProtectiveExit, false);
  assert.equal(serialize(defaults).allow_auto_protective_exit, false);
  assert.equal(
    serialize({ ...defaults, allowAutoProtectiveExit: true }).allow_auto_protective_exit,
    true,
  );
  // 자동 승인 모드에서는 이 옵션이 의미가 없어 켜진 채 저장되지 않는다.
  assert.equal(
    serialize({ ...defaults, approvalMode: "automatic", allowAutoProtectiveExit: true })
      .allow_auto_protective_exit,
    false,
  );
  assert.equal(watchBotJobConfigToFormValues(makeConfig()).allowAutoProtectiveExit, false);
  assert.equal(
    watchBotJobConfigToFormValues(makeConfig({ allow_auto_protective_exit: true }))
      .allowAutoProtectiveExit,
    true,
  );
});

test("WTS #140 R1: 작업 사이징이 전략 YAML 진입 크기를 덮어쓰면 원본 값과 안내를 낸다", () => {
  const base = {
    allow_overnight: false,
    buy_sizing_basis: "fixed_quantity",
    buy_sizing_value: 7,
    strategy_buy_sizing_basis: "equity_pct",
    strategy_buy_sizing_value: 5,
    sources: { buy_sizing: "request" },
  };
  const overridden = describeWatchBotEffectivePolicy({ ...base, sizing_overridden_by_job: true });
  assert.ok(overridden);
  assert.equal(overridden.sizingOverriddenByJob, true);
  assert.equal(overridden.strategySizing, "총자산 5%");
  const notice = watchBotSizingOverrideNotice({ ...base, sizing_overridden_by_job: true });
  assert.ok(notice?.includes("총자산 5%") && notice.includes(overridden.sizing), String(notice));
  // 덮어쓰지 않으면 안내 없음, YAML 값이 없어도 없음.
  assert.equal(watchBotSizingOverrideNotice({ ...base, sizing_overridden_by_job: false }), null);
  assert.equal(
    watchBotSizingOverrideNotice({
      allow_overnight: false,
      buy_sizing_basis: "fixed_quantity",
      buy_sizing_value: 7,
      sizing_overridden_by_job: true,
      sources: {},
    }),
    null,
  );
});

test("WTS #140 R1: 사이징 안내 상태 전이 — 덮어쓰기 → 복귀 클릭 직후 저장 안내 → 해당 없음", () => {
  const overriddenByJob = { strategySizing: "총자산 5%", sizingOverriddenByJob: true };
  assert.equal(watchBotSizingNoticeState(overriddenByJob, true), "overridden");
  // 복귀 버튼을 누른 직후(초안은 전략 기본값 따름): 경고·버튼 대신 저장 안내만.
  assert.equal(watchBotSizingNoticeState(overriddenByJob, false), "revert_on_save");
  // 저장본이 덮어쓰지 않고 초안도 따름이면 없음, 초안만 덮어쓰면 경고.
  const follows = { strategySizing: "총자산 5%", sizingOverriddenByJob: false };
  assert.equal(watchBotSizingNoticeState(follows, false), null);
  assert.equal(watchBotSizingNoticeState(follows, true), "overridden");
  assert.equal(watchBotSizingNoticeState({ strategySizing: null, sizingOverriddenByJob: false }, true), null);
  assert.equal(watchBotSizingNoticeState(null, true), null);
});

test("applyWatchBotFormPatch: 잔량 재주문 선택 시 횟수 0 은 1 로 맞춘다(화면·저장값 일치)", () => {
  const base = { ...buildInitialFormState(), maxCancelReplace: 0 };
  assert.equal(applyWatchBotFormPatch(base, { partialFillPolicy: "replace_remaining" }).maxCancelReplace, 1);
  assert.equal(applyWatchBotFormPatch(base, { partialFillPolicy: "cancel_remaining" }).maxCancelReplace, 0);
  const two = { ...base, maxCancelReplace: 2 };
  assert.equal(applyWatchBotFormPatch(two, { partialFillPolicy: "replace_remaining" }).maxCancelReplace, 2);
});

test("WTS #140 R5b: minCashReservePct 로드·페이로드·검증", () => {
  assert.equal(buildInitialFormState().minCashReservePct, 0);
  assert.equal(
    watchBotJobConfigToFormValues(makeConfig({ min_cash_reserve_pct: 12.5 })).minCashReservePct,
    12.5,
  );
  const req = (minCashReservePct: number) =>
    s8uiRequest({ ...buildInitialFormState(), minCashReservePct });
  assert.equal(req(0).min_cash_reserve_pct, null);
  assert.equal(req(10).min_cash_reserve_pct, 10);
  for (const bad of [-1, 100, 150, Number.NaN]) {
    assert.ok(validateWatchBotJobForm(validInput({ minCashReservePct: bad })).minCashReservePct, String(bad));
  }
  for (const ok of [0, 0.5, 99.9]) {
    assert.equal(validateWatchBotJobForm(validInput({ minCashReservePct: ok })).minCashReservePct, undefined);
  }
});

test("WTS #140 R5b D540: 유효 정책 출처 배지·변동성 기간 병기·ATR 사이징", () => {
  const policy = {
    allow_overnight: true,
    max_open_positions: 3,
    daily_loss_limit_pct: 2,
    min_cash_reserve_pct: 20,
    volatility_target_annual_pct: 15,
    volatility_lookback_bars: 30,
    strategy_volatility_lookback_bars: 20,
    job_volatility_lookback_bars: 30,
    buy_sizing_basis: "atr_risk",
    buy_sizing_value: 1,
    strategy_buy_sizing_basis: "atr_risk",
    strategy_buy_sizing_value: 1,
    strategy_atr_period: 14,
    strategy_atr_multiplier: 2,
    sources: {
      max_open_positions: "request",
      daily_loss_limit_pct: "risk",
      min_cash_reserve_pct: "merged_conservative",
      volatility_target: "merged_conservative",
    },
  };
  assert.equal(describeWatchBotPortfolioLimit(policy, "max_open_positions"), "3종목 · 작업 설정");
  assert.equal(describeWatchBotPortfolioLimit(policy, "daily_loss_limit_pct"), "2% · 전략 YAML");
  assert.equal(describeWatchBotPortfolioLimit(policy, "min_cash_reserve_pct"), "20% · 보수적 병합");
  assert.equal(describeWatchBotPortfolioLimit(policy, "max_drawdown_limit_pct"), null);
  assert.equal(
    describeWatchBotVolatilityLookback(policy),
    "전략 YAML 20봉 · 작업 설정 30봉 → 30봉 적용",
  );
  assert.equal(describeWatchBotVolatilityLookback({ ...policy, job_volatility_lookback_bars: 20 }), null);
  assert.equal(describeWatchBotEffectivePolicy(policy)?.sizing, "ATR 위험 1% (기간 14, 배수 2x)");
});
