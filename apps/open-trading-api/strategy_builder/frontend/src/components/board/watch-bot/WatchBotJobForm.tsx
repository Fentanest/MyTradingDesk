"use client";
import { UniverseBulkImport } from "./UniverseBulkImport";
import { useLiveOrders } from "@/hooks/useLiveOrders";

import { watchBotErrorMessage, watchBotStrategyName, watchBotFormMessage } from "./workspace-display";
import { brokerStopDerivationNotice } from "./WatchBotBrokerStopProtection";

import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Loader2, Play, Search, Trash2 } from "@/generated/frontend-shared/ui/icons";
import { useExecutionBroker } from "@/hooks";
import { STRATEGY_TIMEFRAME_OPTIONS } from "@/generated/frontend-shared/strategy/strategy-timeframes";
import type { Symbol } from "@/types/symbols";
import { useStrategyExecutor } from "@/hooks/useStrategyExecutor";
import { executeStrategy, getStrategyTemplate } from "@/lib/api";
import { parseYamlToBuilderState } from "@/lib/builder/yamlImporter";
import { movingAverageValidationErrors } from "../../../lib/builder/movingAverageValidation";
import { movingAverageRuntimeParamLimits } from "../../../lib/builder/yamlImporter";
import { watchBotDailyBarContext, watchBotDailyBarHint, type WatchBotDailyBarObservation } from "./daily-bar-context";
import { getExecutionProviders } from "@/lib/api/execution";
import { getWatchBotExecutionCapabilities } from "@/lib/api/watch-bot";
import { normalizeWatchBotExecutionForm, type WatchBotExecutionCapabilities } from "@/lib/watch-bot/execution-capabilities";
import type { ExecutionFillKind } from "@/lib/api/execution";
import { LIVE_ONLY_SIMULATION_BLOCK_REASON } from "@/lib/builder/runtimeSupport";
import { buildWatchBotJobRequest } from "@/lib/watch-bot/job-payload";
import {
  normalizeWatchBotStocksForEditor,
} from "@/lib/watch-bot-stocks";
import {
  resolveWatchBotStrategyInfo,
  watchBotStrategyTriggers,
} from "@/lib/watch-bot-strategy";
import {
  watchBotEventSourceDescriptions,
  watchBotMarketForStocks,
  watchBotMinuteInputNotice,
  watchBotRuntimeBlockReasons,
  watchBotSessionOptions,
} from "@/lib/watch-bot/runtime-events";
import type {
  SignalResult,
  StrategyInfo,
  StrategyTimeframe,
} from "@/types/signal";
import { searchDeskSymbols, mergeSearchResults, type DeskSymbolSearch } from "@/lib/api/desk-symbols";
import type {
  UpsertWatchBotJobRequest,
  WatchBotEffectivePolicy,
  WatchBotJobConfig,
  WatchBotStock,
  WatchBotWorkspaceKind,
} from "@/types/watch-bot";
import {
  collectWatchBotJobSafetyWarnings,
  describeWatchBotEffectivePolicy,
  describeWatchBotPortfolioLimit,
  describeWatchBotVolatilityLookback,
  describeWatchBotEquityPctStopNotice,
  watchBotSizingNoticeState,
  watchBotStrategyStopLossBasis,
  useWatchBotJobFormState,
  validateWatchBotJobForm,
  watchBotJobConfigToFormValues,
} from "./useWatchBotJobFormState";

// 단계 이름은 "무엇을 정하는 자리인가"를 사람 말로 적는다. 사용자가 이 기능을
// 처음 요청할 때 쓴 말(2026-08-01)이 기준이다 — "'청산'은 전량 매도라고 해도
// '진입'은 전체 자본의 %만 진입이라던가 몇 주만 산다던가 설정한 금액만큼만
// 진입한다던가 하는 기능이 있어야 해".
const STEPS = [
  "전략",
  "감시 종목",
  "얼마나 사고 팔까",
  "리스크·시간",
  "비용·주문",
  "검토·확인",
];
// 워치봇이 평가할 수 있는 전략 캔들 기준. 라벨은 공용 목록을 그대로 쓴다(시장별 복제 금지).
const WATCH_BOT_TIMEFRAME_IDS: readonly string[] = [
  "1m", "3m", "5m", "10m", "15m", "30m", "60m", "120m", "240m", "1d", "1w",
];
const TIMEFRAMES = STRATEGY_TIMEFRAME_OPTIONS.filter((option) =>
  WATCH_BOT_TIMEFRAME_IDS.includes(option.value),
);

function numberValue(raw: string): number {
  const value = Number(raw);
  return Number.isFinite(value) ? value : 0;
}

/** 빈 칸 = 미입력(null). 0 은 사용자가 넣은 값으로 유지한다. */
function optionalNumberValue(raw: string): number | null {
  if (raw.trim() === "") return null;
  const value = Number(raw);
  return Number.isFinite(value) ? value : null;
}

/** 업종 입력(한 줄에 「종목코드 업종」) ↔ 저장용 JSON 변환. 기존 출처·요인 값은 보존한다. */
function classificationsToLines(json: string): string {
  try {
    const parsed = JSON.parse(json?.trim() || "{}") as Record<string, { sector?: string | null }>;
    return Object.entries(parsed)
      .map(([code, value]) => `${code} ${value?.sector ?? ""}`.trim())
      .join("\n");
  } catch {
    return json;
  }
}

function linesToClassifications(text: string, previousJson: string): string {
  let previous: Record<string, Record<string, unknown>> = {};
  try {
    previous = JSON.parse(previousJson?.trim() || "{}");
  } catch {
    previous = {};
  }
  const next: Record<string, Record<string, unknown>> = {};
  for (const line of text.split("\n")) {
    const match = line.trim().match(/^(\S+)\s+(.+)$/);
    if (!match) continue;
    const [, code, sector] = match;
    next[code] = { sector_source: "manual", ...(previous[code] ?? {}), sector: sector.trim() };
  }
  return JSON.stringify(next);
}

function Field({
  label,
  hint,
  children,
}: {
  label: string;
  hint?: string;
  children: ReactNode;
}) {
  return (
    <label style={{ display: "grid", gap: 5, alignContent: "start" }}>
      <span className="ds-data-sm" style={{ fontWeight: 600 }}>
        {label}
      </span>
      {children}
      {hint ? (
        <span className="ds-caption" style={{ color: "var(--ds-ink-muted)" }}>
          {hint}
        </span>
      ) : null}
    </label>
  );
}

function Check({
  checked,
  onChange,
  label,
  disabled = false,
}: {
  checked: boolean;
  onChange: (next: boolean) => void;
  label: string;
  disabled?: boolean;
}) {
  return (
    <label className="ds-row ds-data-sm ds-watchbot-check-row" style={{ gap: 7, cursor: "pointer" }}>
      <input
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(event) => onChange(event.target.checked)}
      />
      {label}
    </label>
  );
}

function strategyParams(
  strategy: StrategyInfo | null,
): Record<string, number | string> {
  if (!strategy) return {};
  return Object.fromEntries(
    strategy.params.map((param) => [param.name, param.default]),
  );
}

interface WatchBotStockFieldProps {
  value: WatchBotStock[];
  onChange: (stocks: WatchBotStock[]) => void;
}

type WatchBotSearchResult = Omit<Symbol, "exchange"> & { exchange: string | null };

export function WatchBotStockField({ value, onChange }: WatchBotStockFieldProps) {
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<WatchBotSearchResult[]>([]);
  const [searchNotice, setSearchNotice] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const searchVersion = useRef(0);
  const selected = useMemo(
    () => new Set(value.map((stock) => stock.code.toUpperCase())),
    [value],
  );

  useEffect(() => {
    const trimmed = query.trim();
    const version = ++searchVersion.current;
    const timer = window.setTimeout(() => {
      setSearchNotice(null);
      if (!trimmed) {
        setResults([]);
        setLoading(false);
        return;
      }
      setLoading(true);
      const responses: DeskSymbolSearch[] = [{ items: [] }, { items: [] }];
      const received = new Set<number>();
      const publish = () => {
        if (searchVersion.current !== version) return;
        setResults(mergeSearchResults(responses));
        if (received.size === 2) setLoading(false);
        setSearchNotice(responses.some(result => result.partial || result.warning)
          ? "일부 결과만 표시" : responses.some(result => result.stale) ? "이전 목록" : null);
      };
      void Promise.all((["kr", "us"] as const).map((market, index) =>
        searchDeskSymbols(market, trimmed, 8, {
          isCancelled: () => searchVersion.current !== version,
          onResult: result => { received.add(index); responses[index] = result; publish(); },
        }).catch(() => { received.add(index); responses[index] = { items: [], partial: true }; publish(); }),
      )).finally(() => {
        if (searchVersion.current === version) setLoading(false);
      });
    }, trimmed ? 180 : 0);
    return () => {
      window.clearTimeout(timer);
      searchVersion.current = version + 1;
    };
  }, [query]);

  const add = (stock: WatchBotStock) => {
    if (selected.has(stock.code.toUpperCase())) return;
    onChange(normalizeWatchBotStocksForEditor([...value, stock]));
    setQuery("");
    setResults([]);
  };
  const patch = (code: string, next: Partial<WatchBotStock>) => {
    onChange(
      normalizeWatchBotStocksForEditor(
        value.map((stock) =>
          stock.code === code ? { ...stock, ...next } : stock,
        ),
      ),
    );
  };

  return (
    <div style={{ display: "grid", gap: "var(--ds-space-sm)" }}>
      <div style={{ position: "relative" }}>
        <Search
          className="ds-icon ds-icon--sm"
          style={{
            position: "absolute",
            left: 10,
            top: 10,
            color: "var(--ds-ink-muted)",
          }}
        />
        <input
          className="ds-input"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder="국장·미장 종목명·코드 검색"
          style={{ width: "100%", paddingLeft: 32 }}
        />
        {query.trim() ? (
          <div
            className="ds-card"
            style={{
              position: "absolute",
              zIndex: 20,
              inset: "42px 0 auto",
              padding: 6,
              maxHeight: 220,
              overflow: "auto",
            }}
          >
            {loading ? (
              <div className="ds-empty">
                <Loader2 className="ds-icon ds-icon--sm" /> 검색 중
              </div>
            ) : null}
            {!loading && searchNotice ? (
              <div role="status" className="ds-empty">{searchNotice}</div>
            ) : null}
            {!loading && !searchNotice && results.length === 0 ? (
              <div className="ds-empty">검색 결과 없음</div>
            ) : null}
            {results.map((result) => (
              <button
                key={`${result.exchange ?? ""}:${result.code}`}
                type="button"
                className="ds-btn ds-btn--utility"
                disabled={selected.has(result.code.toUpperCase())}
                onClick={() =>
                  add({
                    code: result.code,
                    name: result.name,
                    exchange: result.exchange ?? "",
                    exchange_name: result.exchange_name,
                  })
                }
                style={{
                  width: "100%",
                  justifyContent: "space-between",
                  marginBottom: 4,
                }}
              >
                <span>
                  {result.name} · {result.code}
                </span>
                <span>{result.exchange_name ?? result.exchange}</span>
              </button>
            ))}
          </div>
        ) : null}
      </div>
      <p className="ds-caption">
        국장과 미장 종목은 별도 작업으로 설정하세요.
      </p>
      <UniverseBulkImport value={value} onChange={onChange} />
      <div className="ds-table-scroll" style={{ maxHeight: 280 }}>
        <table className="ds-table">
          <thead>
            <tr>
              <th>종목</th>
              <th className="ds-t-right">개별 한도금액</th>
              <th className="ds-t-right">개별 한도비중</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {value.length === 0 ? (
              <tr>
                <td colSpan={4} className="ds-empty">
                  감시 종목을 추가하세요.
                </td>
              </tr>
            ) : null}
            {value.map((stock) => (
              <tr key={stock.code}>
                <td>
                  <strong>{stock.name || stock.code}</strong>{" "}
                  <span className="ds-caption">{stock.code}</span>
                </td>
                <td>
                  <input
                    className="ds-input ds-t-right"
                    type="number"
                    min={0}
                    value={stock.position_limit_amount ?? ""}
                    onChange={(event) =>
                      patch(stock.code, {
                        position_limit_amount:
                          numberValue(event.target.value) || null,
                      })
                    }
                  />
                </td>
                <td>
                  <input
                    className="ds-input ds-t-right"
                    type="number"
                    min={0}
                    max={100}
                    value={stock.position_limit_ratio_pct ?? ""}
                    onChange={(event) =>
                      patch(stock.code, {
                        position_limit_ratio_pct:
                          numberValue(event.target.value) || null,
                      })
                    }
                  />
                </td>
                <td>
                  <button
                    type="button"
                    className="ds-icon-btn"
                    aria-label={`${stock.name} 제거`}
                    onClick={() =>
                      onChange(value.filter((item) => item.code !== stock.code))
                    }
                  >
                    <Trash2 className="ds-icon ds-icon--sm" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export interface WatchBotJobFormProps {
  kind: WatchBotWorkspaceKind;
  config?: WatchBotJobConfig | null;
  busy: boolean;
  liveConfirmed: boolean;
  onLiveConfirmed: (confirmed: boolean) => void;
  onCancel: () => void;
  onSave: (
    request: UpsertWatchBotJobRequest,
    runAfterSave: boolean,
  ) => Promise<void>;
  hasPersistedPendingOrder?: boolean;
  /** SPL-S8-UI: 저장된 작업의 서버 유효 정책(요약 응답). 새 작업은 없음. */
  effectivePolicy?: WatchBotEffectivePolicy | null;
  /** 실행 원천에서 확인한 지표별 봉 수. 현재 응답에 없으면 전달하지 않는다. */
  dailyBarObservation?: WatchBotDailyBarObservation;
}

/** 작업 사이징이 전략 YAML 진입 크기를 덮어쓸 때의 경고와 1클릭 복귀(D: WTS #140 R1). */
function SizingOverrideNotice({
  policy,
  draftOverrides,
  onRevert,
}: {
  policy: WatchBotEffectivePolicy | null | undefined;
  draftOverrides: boolean;
  onRevert: () => void;
}) {
  const text = policy ? describeWatchBotEffectivePolicy(policy) : null;
  const state = watchBotSizingNoticeState(text, draftOverrides);
  if (!text || !state) return null;
  if (state === "revert_on_save") {
    return (
      <span className="ds-caption" style={{ color: "var(--ds-ink-muted)" }}>
        저장하면 전략 기본값({text.strategySizing})으로 복귀합니다.
      </span>
    );
  }
  return (
    <span className="ds-caption" style={{ color: "var(--ds-warning)" }}>
      전략 YAML 진입 크기({text.strategySizing})가 작업 설정
      ({text.sizingOverriddenByJob ? text.sizing : "새로 지정한 값"})으로 덮어씌워졌습니다.{" "}
      <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={onRevert}>
        전략 기본값 따름으로 복귀
      </button>
    </span>
  );
}

/** 서버가 해석한 현재 적용값·출처 한 줄. 화면은 규칙을 계산하지 않는다. */
function EffectiveNote({
  policy,
  pick,
}: {
  policy: WatchBotEffectivePolicy | null | undefined;
  pick: (text: NonNullable<ReturnType<typeof describeWatchBotEffectivePolicy>>) => string;
}) {
  if (!policy) {
    return (
      <span className="ds-caption" style={{ color: "var(--ds-ink-muted)" }}>
        저장하면 실제 적용값이 여기에 표시됩니다.
      </span>
    );
  }
  const text = describeWatchBotEffectivePolicy(policy);
  if (!text) {
    return (
      <span className="ds-caption" style={{ color: "var(--ds-danger)" }}>
        설정 확인 실패
      </span>
    );
  }
  return (
    <span className="ds-caption" style={{ color: "var(--ds-ink-muted)" }}>
      현재 적용(저장된 설정 기준): {pick(text)}
    </span>
  );
}

/** D540: 서버 유효 정책의 포트폴리오 한도 적용값·출처를 그대로 보여준다(우선순위는 서버가 정함). */
function PortfolioLimitNote({
  policy,
  field,
}: {
  policy: WatchBotEffectivePolicy | null | undefined;
  field: Parameters<typeof describeWatchBotPortfolioLimit>[1];
}) {
  const text = describeWatchBotPortfolioLimit(policy, field);
  if (!text) return null;
  return (
    <span className="ds-caption" style={{ color: "var(--ds-ink-muted)" }}>
      현재 적용: {text}
    </span>
  );
}

export function WatchBotJobForm({
  kind,
  config,
  busy,
  liveConfirmed,
  onLiveConfirmed,
  onCancel,
  onSave,
  hasPersistedPendingOrder = false,
  effectivePolicy = null,
  dailyBarObservation,
}: WatchBotJobFormProps) {
  const liveOrders = useLiveOrders();
  const [step, setStep] = useState(0);
  const [strategyId, setStrategyId] = useState(config?.strategy_id ?? "");
  const [params, setParams] = useState<Record<string, number | string>>(() =>
    Object.fromEntries(
      Object.entries(config?.params ?? {}).filter(
        (entry): entry is [string, number | string] =>
          ["number", "string"].includes(typeof entry[1]),
      ),
    ),
  );
  const [signals, setSignals] = useState<SignalResult[]>([]);
  const [previewing, setPreviewing] = useState(false);
  const [localError, setLocalError] = useState("");
  useEffect(() => {
    setLocalError("");
  }, [step]);
  const [runAfterSave, setRunAfterSave] = useState(false);
  const [configuredProviders, setConfiguredProviders] = useState<string[] | null>(null);
  const [providerFillKinds, setProviderFillKinds] = useState<
    Record<string, ExecutionFillKind>
  >({});
  const [credentialError, setCredentialError] = useState<string | null>(null);
  const { provider, providerLabel, profileLabel } = useExecutionBroker();
  const seededValues = useMemo(
    () => (config ? watchBotJobConfigToFormValues(config) : undefined),
    [config],
  );
  const form = useWatchBotJobFormState({ initialValues: seededValues });
  // 입력 중 원문(미완성 줄 포함)은 화면에만 두고, 저장용 JSON 은 완성된 줄만 변환한다.
  const [sectorText, setSectorText] = useState(() =>
    classificationsToLines(form.riskClassificationsJson),
  );
  const market = watchBotMarketForStocks(form.stocks);
  const usesUsMarket = market === "us";
  const minuteInputNotice = watchBotMinuteInputNotice(market, form.signalTimeframe, form.marketSession);
  const currencyLabel = usesUsMarket ? "USD" : "KRW";
  const marketTimeZoneLabel = usesUsMarket ? "ET(미 동부)" : "KST";
  const executionKey = `${kind}:${provider}:${market}`;
  const [executionInput, setExecutionInput] = useState<{
    key: string; capabilities: WatchBotExecutionCapabilities | null; error: string | null;
  } | null>(null);
  const executionCapabilities = executionInput?.key === executionKey ? executionInput.capabilities : null;
  const executionError = executionInput?.key === executionKey ? executionInput.error : null;
  useEffect(() => {
    if (market !== "kr" && market !== "us") return;
    let active = true;
    void getWatchBotExecutionCapabilities(kind, provider, market).then(capabilities => {
      if (active) setExecutionInput({ key: executionKey, capabilities, error: null });
    }).catch(() => {
      if (active) setExecutionInput({ key: executionKey, capabilities: null, error: "주문 설정 조회 실패" });
    });
    return () => { active = false; };
  }, [executionKey, kind, market, provider]);
  useEffect(() => {
    if (!executionCapabilities) return;
    const next = normalizeWatchBotExecutionForm(form, executionCapabilities);
    if (Object.entries(next).some(([key, value]) => form[key as keyof typeof next] !== value)) {
      form.patchFormState(next);
    }
  }, [executionCapabilities, form]);
  const executionVenues = executionCapabilities?.venue_candidates ?? [];
  useEffect(() => {
    let active = true;
    void getExecutionProviders()
      .then((data) => {
        if (!active) return;
        setConfiguredProviders(
          data.providers
            .filter((item) => item.profiles.includes("prod"))
            .map((item) => item.provider),
        );
        setProviderFillKinds(
          Object.fromEntries(
            data.providers.map((item) => [item.provider, item.fill_kind]),
          ),
        );
        setCredentialError(null);
      })
      .catch((error: unknown) => {
        if (!active) return;
        setConfiguredProviders([]);
        setCredentialError(
          watchBotErrorMessage(error, "계좌 연결 조회 실패"),
        );
      });
    return () => {
      active = false;
    };
  }, []);
  const executor = useStrategyExecutor();
  const fallback = useMemo(
    () =>
      config
        ? resolveWatchBotStrategyInfo(executor.strategies, {
            id: config.id,
            strategy_id: config.strategy_id,
            strategy_name: config.strategy_name,
            strategy_kind: config.strategy_kind,
            builder_state: config.builder_state,
          }).strategy
        : null,
    [config, executor.strategies],
  );
  const strategies = useMemo(() => {
    if (
      !fallback ||
      executor.strategies.some((strategy) => strategy.id === fallback.id)
    )
      return executor.strategies;
    return [fallback, ...executor.strategies];
  }, [executor.strategies, fallback]);
  const strategy =
    strategies.find((item) => item.id === strategyId) ?? fallback;
  const equityPctStopNotice = describeWatchBotEquityPctStopNotice({
    policyBasis: effectivePolicy?.stop_loss_basis,
    strategyBasis: watchBotStrategyStopLossBasis(strategy),
    savedStrategyId: config?.strategy_id,
    selectedStrategyId: strategy?.id,
    dryRun: kind === "dry-run",
  });
  const dailyBarContext = watchBotDailyBarContext(strategy, form.stocks, form.marketSession, form.signalTimeframe, params);
  const [barContext, setBarContext] = useState<{ key: string; invalidated?: WatchBotDailyBarObservation }>({ key: dailyBarContext });
  // 선택 변경 직후와 A→B→A 복귀 모두 이전 관측을 재사용하지 않는다.
  if (barContext.key !== dailyBarContext) {
    setBarContext({ key: dailyBarContext, invalidated: dailyBarObservation });
  }
  const availableDailyBars = barContext.key === dailyBarContext && dailyBarObservation !== barContext.invalidated
    && dailyBarObservation?.contextKey === dailyBarContext ? dailyBarObservation.counts : undefined;
  const [periodValidationYaml, setPeriodValidationYaml] = useState<{ id: string; yaml: string } | null>(null);
  const [periodValidationLoadError, setPeriodValidationLoadError] = useState("");
  useEffect(() => {
    let active = true;
    setPeriodValidationYaml(null);
    setPeriodValidationLoadError("");
    if (strategy && !strategy.builder_state) {
      void getStrategyTemplate(strategy.id).then((response) => {
        if (active) setPeriodValidationYaml({ id: strategy.id, yaml: response.data.yaml });
      }).catch(() => {
        if (active) setPeriodValidationLoadError("전략을 불러오지 못했습니다");
      });
    }
    return () => { active = false; };
  }, [strategy?.id, strategy?.builder_state]);
  const dailyBuyLimit = useMemo(() => {
    if (strategy?.builder_state) return strategy.builder_state.risk.maxDailyBuysPerSymbol ?? null;
    if (periodValidationYaml?.id !== strategy?.id || !periodValidationYaml) return undefined;
    try { return parseYamlToBuilderState(periodValidationYaml.yaml).state.risk.maxDailyBuysPerSymbol ?? null; }
    catch { return undefined; }
  }, [strategy, periodValidationYaml]);
  const periodErrors = useMemo(() => {
    if (!strategy) return [];
    if (strategy.builder_state) return movingAverageValidationErrors(strategy.builder_state, form.signalTimeframe, params, "builder_state", availableDailyBars);
    if (periodValidationLoadError) return [periodValidationLoadError];
    if (periodValidationYaml?.id !== strategy.id) return ["전략 기간을 확인하고 있습니다"];
    try {
      return movingAverageValidationErrors(parseYamlToBuilderState(periodValidationYaml.yaml, params).state, form.signalTimeframe, params, "server_yaml", availableDailyBars);
    } catch {
      return ["전략의 기간 설정을 확인해 주세요"];
    }
  }, [strategy, form.signalTimeframe, params, periodValidationYaml, periodValidationLoadError, availableDailyBars]);
  const periodParamLimits = useMemo(() => {
    if (strategy?.builder_state || periodValidationYaml?.id !== strategy?.id || !periodValidationYaml) return {};
    try { return movingAverageRuntimeParamLimits(periodValidationYaml.yaml, params, form.signalTimeframe, availableDailyBars); }
    catch { return {}; }
  }, [strategy, periodValidationYaml, params, form.signalTimeframe, availableDailyBars]);
  const triggerDefinitions = watchBotStrategyTriggers(strategy);
  const triggers = triggerDefinitions.map((definition) => definition.value);
  const hasLiveOnlyTrigger = triggerDefinitions.some(
    (definition) => definition.backtest === "live_only",
  );
  const sessionOptions = watchBotSessionOptions(market);
  const fillKind = configuredProviders == null
    ? null
    : (providerFillKinds[provider] ?? "none");
  const sourceDescriptions = watchBotEventSourceDescriptions(
    triggers,
    provider,
    market,
    form.marketSession,
    fillKind,
  );
  const runtimeBlockReasons = watchBotRuntimeBlockReasons({
    kind,
    triggers,
    provider,
    market,
    marketSession: form.marketSession,
    configuredProviders,
    fillKind,
    credentialError,
    hasPersistedPendingOrder,
  });
  const validation = validateWatchBotJobForm({
    jobName: form.jobName,
    hasStrategy: Boolean(strategy),
    stockCount: form.stocks.length,
    market,
    marketSession: form.marketSession,
    buySizingFollowsStrategy: form.buySizingFollowsStrategy,
    buySizingNeedsChoice: form.buySizingNeedsChoice,
    buySizingBasis: form.buySizingBasis,
    buySizingValue: form.buySizingValue,
    riskStopLossPct: form.riskStopLossPct,
    sellSizingBasis: form.sellSizingBasis,
    sellSizingValue: form.sellSizingValue,
    allowOvernight: form.allowOvernight,
    forceExitAtHhmm: form.forceExitAtHhmm,
    entryAllowedAfterHhmm: form.entryAllowedAfterHhmm,
    entryAllowedBeforeHhmm: form.entryAllowedBeforeHhmm,
    maxSectorExposurePct: form.maxSectorExposurePct,
    maxFactorExposurePct: form.maxFactorExposurePct,
    riskClassificationsJson: form.riskClassificationsJson,
    maxPairCorrelation: form.maxPairCorrelation,
    minCashReservePct: form.minCashReservePct,
    rejectionRateLimitPct: form.rejectionRateLimitPct,
    rejectionWindowOrders: form.rejectionWindowOrders,
    rejectionMinSamples: form.rejectionMinSamples,
  });
  const validationMessages = Object.values(validation);
  const shownBlockReasons = runtimeBlockReasons.filter(
    (reason) => !validationMessages.includes(reason),
  );
  const warnings = collectWatchBotJobSafetyWarnings(form, {
    dryRun: kind === "dry-run",
  });

  const chooseStrategy = (id: string) => {
    const next = strategies.find((item) => item.id === id) ?? null;
    setStrategyId(id);
    setParams(strategyParams(next));
    setSignals([]);
  };
  const previewSignals = async () => {
    if (!strategy || form.stocks.length === 0) return;
    if (periodErrors.length) { setLocalError(periodErrors.join("\n")); return; }
    if (hasLiveOnlyTrigger) {
      setLocalError(LIVE_ONLY_SIMULATION_BLOCK_REASON);
      return;
    }
    setPreviewing(true);
    setLocalError("");
    try {
      const response = await executeStrategy(
        strategy.id,
        form.stocks.map((stock) => stock.code),
        params,
        strategy.source === "local" || strategy.isLocal
          ? strategy.builder_state
          : undefined,
        form.signalTimeframe,
        usesUsMarket ? form.usDailySignalTiming : undefined,
      );
      setSignals(response.results ?? []);
      if (response.status !== "success")
        setLocalError(watchBotErrorMessage(response.message, "신호 미리보기 조회 실패"));
    } catch (error) {
      setLocalError(
        watchBotErrorMessage(error, "신호 미리보기 조회 실패"),
      );
    } finally {
      setPreviewing(false);
    }
  };
  const submit = async () => {
    if (kind === "live-order" && (runAfterSave || config?.enabled) && !liveOrders.enabled) {
      setLocalError(liveOrders.message ?? "실전 주문 설정 확인 중");
      return;
    }
    const messages = [...Object.values(validation), ...periodErrors];
    if (messages.length > 0 || !strategy) {
      setLocalError(messages[0] ?? "전략을 선택하세요");
      return;
    }
    if (!executionCapabilities) {
      setLocalError(executionError ?? "주문 설정을 확인 중입니다. 잠시 후 다시 저장해 주세요");
      return;
    }
    if (
      kind === "live-order" &&
      (runAfterSave || config?.enabled) &&
      !liveConfirmed
    ) {
      setLocalError("실계좌 저장·실행 전 실계좌 확인이 필요합니다");
      return;
    }
    if ((runAfterSave || config?.enabled) && runtimeBlockReasons.length > 0) {
      setLocalError(runtimeBlockReasons[0]);
      return;
    }
    const request = buildWatchBotJobRequest({
      kind,
      values: { ...form, ...normalizeWatchBotExecutionForm(form, executionCapabilities) },
      strategy,
      params,
      id: config?.id,
      enabled: runAfterSave ? true : (config?.enabled ?? false),
      liveConfirmed,
    });
    try {
      await onSave(request, runAfterSave);
    } catch (error) {
      setLocalError(watchBotErrorMessage(error, "작업 저장 실패"));
    }
  };

  return (
    <div style={{ display: "grid", gap: "var(--ds-space-md)" }}>
      {equityPctStopNotice ? (
        <div className="ds-card" role="note" data-testid="watch-bot-equity-pct-stop-notice">
          {equityPctStopNotice}
        </div>
      ) : null}
      {kind === "live-order" ? (
        <div
          className="ds-card"
          role="note"
          style={{ borderColor: "var(--ds-danger)", color: "var(--ds-danger)", fontWeight: 700, fontSize: "1.05rem" }}
        >
          실전 — 실계좌 작업을 만드는 중입니다. 저장·시작하면 실제 계좌로 주문이 나갈 수 있습니다.
        </div>
      ) : null}
      <div className="ds-row" style={{ flexWrap: "wrap", gap: 6 }}>
        {STEPS.map((label, index) => (
          <button
            key={label}
            type="button"
            className={`ds-btn ds-btn--sm ${step === index ? "ds-btn--primary" : "ds-btn--utility"}`}
            onClick={() => setStep(index)}
          >
            {index + 1}. {label}
          </button>
        ))}
      </div>

      {step === 0 ? (
        <div className="ds-grid-2">
          <Field label="작업 이름">
            <input
              className="ds-input"
              value={form.jobName}
              onChange={(event) => form.setJobName(event.target.value)}
            />
          </Field>
          <Field
            label="전략"
            hint="기본 전략이나 내 전략을 선택하세요."
          >
            <select
              id="watchbot-strategy-select"
              aria-label="전략"
              className="ds-select"
              value={strategy?.id ?? ""}
              onChange={(event) => chooseStrategy(event.target.value)}
            >
              <option value="">전략 선택</option>
              <optgroup label="기본 전략">
                {strategies
                  .filter((item) => item.source !== "local")
                  .map((item) => (
                    <option key={item.id} value={item.id}>
                      {item.source === "local" || item.isLocal ? item.name : watchBotStrategyName(item.name)}
                    </option>
                  ))}
              </optgroup>
              <optgroup label="내 전략">
                {strategies
                  .filter((item) => item.source === "local" || item.isLocal)
                  .map((item) => (
                    <option key={item.id} value={item.id}>
                      {item.source === "local" || item.isLocal ? item.name : watchBotStrategyName(item.name)}
                    </option>
                  ))}
              </optgroup>
            </select>
          </Field>
          {strategy ? (
            <div className="ds-card" style={{ gridColumn: "1 / -1" }}>
              <div className="ds-card-head">
                <strong>{strategy.name}</strong>
                <span className="ds-caption">평가 사건 {triggerDefinitions.length}개</span>
              </div>
              <div className="ds-row" style={{ flexWrap: "wrap", gap: 6 }}>
                {triggerDefinitions.map((definition) => (
                  <span
                    key={definition.value}
                    className="ds-badge ds-badge--muted"
                    title={definition.description}
                  >
                    {definition.label}
                  </span>
                ))}
              </div>
            </div>
          ) : null}
          {executor.error ? (
            <div
              className="ds-card ds-data-sm"
              style={{
                color: "var(--ds-danger)",
                borderColor: "var(--ds-danger)",
              }}
            >
              전략 목록 조회 실패
            </div>
          ) : null}
          <Field label="전략 캔들 기준">
            <select
              id="watchbot-timeframe-select"
              aria-label="전략 캔들 기준"
              className="ds-select"
              value={form.signalTimeframe}
              onChange={(event) =>
                form.setSignalTimeframe(event.target.value as StrategyTimeframe)
              }
            >
              {TIMEFRAMES.map(({ value: id, label }) => (
                <option key={id} value={id}>
                  {label}
                </option>
              ))}
            </select>
          </Field>
          <Field label="평가 주기(초)">
            <input
              className="ds-input"
              type="number"
              min={10}
              value={form.intervalSeconds}
              onChange={(event) =>
                form.setIntervalSeconds(numberValue(event.target.value))
              }
            />
          </Field>
          {strategy?.params.map((param) => (
            <Field
              key={param.name}
              label={param.label || param.name}
              hint={periodParamLimits[param.name] !== undefined ? watchBotDailyBarHint(periodParamLimits[param.name]) : param.description}
            >
              <input
                className="ds-input"
                type={typeof param.default === "number" ? "number" : "text"}
                value={params[param.name] ?? param.default}
                max={periodParamLimits[param.name]}
                aria-invalid={periodParamLimits[param.name] !== undefined && Number(params[param.name] ?? param.default) > periodParamLimits[param.name]}
                onChange={(event) => {
                  if (periodParamLimits[param.name] !== undefined && Number(event.target.value) > periodParamLimits[param.name]) return;
                  setParams((current) => ({
                    ...current,
                    [param.name]:
                      typeof param.default === "number"
                        ? numberValue(event.target.value)
                        : event.target.value,
                  }));
                }}
              />
            </Field>
          ))}
          <div style={{ gridColumn: "1 / -1" }}>
            <button
              type="button"
              className="ds-btn ds-btn--utility"
              disabled={
                previewing ||
                !strategy ||
                form.stocks.length === 0 ||
                periodErrors.length > 0 ||
                hasLiveOnlyTrigger
              }
              title={
                hasLiveOnlyTrigger
                  ? LIVE_ONLY_SIMULATION_BLOCK_REASON
                  : undefined
              }
              onClick={() => void previewSignals()}
            >
              <Play className="ds-icon ds-icon--sm" />{" "}
              {previewing ? "평가 중" : "신호 미리보기"}
            </button>
            {hasLiveOnlyTrigger ? (
              <p className="ds-caption" style={{ marginTop: 6 }}>
                {LIVE_ONLY_SIMULATION_BLOCK_REASON} (저장은 가능하며 시작·프리뷰·백테스트만 차단됩니다.)
              </p>
            ) : null}
            {signals.length > 0 ? (
              <div className="ds-table-scroll" style={{ marginTop: 8 }}>
                <table className="ds-table">
                  <thead>
                    <tr>
                      <th>종목</th>
                      <th>액션</th>
                      <th>강도</th>
                      <th>조건</th>
                    </tr>
                  </thead>
                  <tbody>
                    {signals.map((signal) => (
                      <tr key={signal.code}>
                        <td>
                          {signal.name} · {signal.code}
                        </td>
                        <td>{signal.action}</td>
                        <td>{Math.round(signal.strength * 100)}%</td>
                        <td>{signal.reason}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : null}
          </div>
        </div>
      ) : null}

      {step === 1 ? (
        <div style={{ display: "grid", gap: "var(--ds-space-md)" }}>
          <WatchBotStockField value={form.stocks} onChange={form.setStocks} />
          {market === "kr" || market === "us" ? (
            <Field
              label="대상 세션 (필수)"
              hint={`${market === "kr" ? "국장" : "미장"} 세션을 직접 고릅니다. 저장 뒤 시간이 지나도 자동 변경하지 않습니다.`}
            >
              <select
                className="ds-select"
                value={form.marketSession}
                onChange={(event) => form.setMarketSession(event.target.value)}
              >
                <option value="">세션 선택</option>
                {form.marketSession &&
                !sessionOptions.some((option) => option.value === form.marketSession) ? (
                  <option value={form.marketSession} disabled>
                    {form.marketSession} · 현재 시장과 불일치
                  </option>
                ) : null}
                {sessionOptions.map((option) => (
                  <option key={option.value} value={option.value}>
                    {option.label} · {option.description}
                  </option>
                ))}
              </select>
              {validation.marketSession ? (
                <span className="ds-caption" style={{ color: "var(--ds-danger)" }}>
                  {validation.marketSession}
                </span>
              ) : null}
            </Field>
          ) : null}
          {minuteInputNotice ? (
            <div
              role="note"
              className="ds-caption"
              data-testid="watch-bot-minute-input-notice"
              style={{ color: "var(--ds-ink-secondary)" }}
            >
              {minuteInputNotice}
            </div>
          ) : null}
          {usesUsMarket ? (
            <div
              role="radiogroup"
              aria-label="미장 일봉 신호 시점"
              data-watch-bot-us-daily-signal-timing=""
              className="ds-card"
              style={{ display: "grid", gap: "var(--ds-space-sm)" }}
            >
              <strong>미장 일봉 신호 시점</strong>
              <label className="ds-row" style={{ alignItems: "flex-start", gap: 8 }}>
                <input
                  type="radio"
                  name="us-daily-signal-timing"
                  value="after_settlement"
                  checked={form.usDailySignalTiming === "after_settlement"}
                  onChange={() => form.setUsDailySignalTiming("after_settlement")}
                />
                <span>
                  <span>정산 뒤 신호 (권장)</span>
                  <span className="ds-caption" style={{ display: "block" }}>
                    다음 평일 ET 09:30 이후 야간 정산이 끝난 확정 일봉만으로 신호를 평가합니다. (미장 일봉 전략 및 분봉 전략의 1일 보조 지표에 적용)
                  </span>
                </span>
              </label>
              <label className="ds-row" style={{ alignItems: "flex-start", gap: 8 }}>
                <input
                  type="radio"
                  name="us-daily-signal-timing"
                  value="at_market_close"
                  checked={form.usDailySignalTiming === "at_market_close"}
                  onChange={() => form.setUsDailySignalTiming("at_market_close")}
                />
                <span>
                  <span>장 마감 즉시 신호</span>
                  <span className="ds-caption" style={{ display: "block" }}>
                    정규장 마감(ET 16:00) 직후 즉시 신호를 평가합니다. 주의: 이 시점 거래량은 최종 거래량의 약 1/8 수준(부분치)이며, ET 16:00~18:05 사이 종가·고저가도 변동될 수 있습니다.
                  </span>
                </span>
              </label>
            </div>
          ) : null}
          {market === "kr" ? (
            <div>
              <Check
                label="VI 때 매수 막기"
                checked={form.blockBuyOnVi}
                onChange={form.setBlockBuyOnVi}
              />
              <p className="ds-caption">
                실전에서 매수 후보 종목의 VI가 발동 중이거나 확인되지 않으면 신규 매수를 막습니다.
                시장 전체 서킷브레이커·사이드카로 매수를 막는 기능은 제공하지 않습니다(증권사가 현재 상태를 조회할 공식 경로를 주지 않음).
              </p>
              {form.viBlockMigratedFromMarketHalt ? (
                <p className="ds-caption">
                  기존 ‘VI·서킷·사이드카 때 매수 막기’ 설정이 ‘VI 때 매수 막기’로 옮겨졌습니다.
                </p>
              ) : null}
            </div>
          ) : null}
          {market === "mixed" ? (
            <div className="ds-card ds-data-sm" style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)" }}>
              국장과 미장 종목은 별도 작업으로 설정하세요.
            </div>
          ) : null}
        </div>
      ) : null}

      {step === 2 ? (
        <div className="ds-grid-3">
          <Field label="한 번에 얼마나 살까">
            <select
              className="ds-select"
              value={
                form.buySizingFollowsStrategy
                  ? "strategy_default"
                  : form.buySizingBasis
              }
              onChange={(event) =>
                event.target.value === "strategy_default"
                  ? form.setBuySizingFollowsStrategy(true)
                  : form.patchFormState({
                      buySizingFollowsStrategy: false,
                      buySizingNeedsChoice: false,
                      buySizingBasis: event.target
                        .value as typeof form.buySizingBasis,
                    })
              }
            >
              <option value="strategy_default">전략 기본값 따름</option>
              <option value="fixed_quantity">정해둔 주식 수만큼</option>
              <option value="available_cash_pct">남은 현금의 일정 비율만큼</option>
              <option value="risk_per_trade_pct">한 번에 잃어도 되는 금액에 맞춰서</option>
            </select>
          </Field>
          <Field
            label={
              form.buySizingFollowsStrategy
                ? "매수 크기 (전략 기본값 사용 중)"
                : form.buySizingBasis === "fixed_quantity"
                  ? "몇 주씩 살까"
                  : form.buySizingBasis === "available_cash_pct"
                    ? "남은 현금의 몇 %"
                    : "한 번에 감수할 손실 (%)"
            }
          >
            <input
              className="ds-input"
              type="number"
              min={0}
              disabled={form.buySizingFollowsStrategy}
              value={
                form.buySizingNeedsChoice
                  ? ""
                  : form.buySizingBasis === "fixed_quantity"
                    ? form.quantityPerTrade
                    : form.buySizingValue
              }
              onChange={(event) =>
                form.buySizingBasis === "fixed_quantity"
                  ? form.setQuantityPerTrade(numberValue(event.target.value))
                  : form.setBuySizingValue(numberValue(event.target.value))
              }
            />
            {validation.buySizingValue ? (
              <span className="ds-caption" style={{ color: "var(--ds-danger)" }}>
                {validation.buySizingValue}
              </span>
            ) : null}
            <EffectiveNote policy={effectivePolicy} pick={(t) => t.sizing} />
            <SizingOverrideNotice
              policy={effectivePolicy}
              draftOverrides={!form.buySizingFollowsStrategy}
              onRevert={() => form.setBuySizingFollowsStrategy(true)}
            />
          </Field>
          {/* 이 값은 **수량 계산에만** 쓴다 — 실제 손절 주문을 걸지 않는다
              (`sizing.rs`: 트레이드당 리스크 ÷ 손절 거리 = 살 주수).
              실제 손절은 다음 단계의 보호 손절가·리스크 설정이 건다. */}
          <Field
            label="손절까지 몇 % 떨어질 것으로 볼까"
            hint="수량 계산에만 쓰는 값입니다. 실제 손절 주문은 다음 단계에서 겁니다"
          >
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.riskStopLossPct}
              onChange={(event) =>
                form.setRiskStopLossPct(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="팔 때 얼마나 팔까">
            <select
              className="ds-select"
              value={form.sellSizingBasis}
              onChange={(event) =>
                form.setSellSizingBasis(
                  event.target.value as typeof form.sellSizingBasis,
                )
              }
            >
              <option value="full">가진 것 전부</option>
              <option value="fixed_quantity">정해둔 주식 수만큼</option>
              <option value="holding_pct">가진 것의 일정 비율만큼</option>
            </select>
          </Field>
          {/* 종전 라벨은 어느 경우에나 "매도 값" 이라 무슨 숫자인지 알 수 없었다.
              매수 쪽처럼 고른 방식에 따라 무엇을 적는 칸인지 바꿔 말한다. */}
          <Field
            label={
              form.sellSizingBasis === "full"
                ? "매도 크기 (가진 것 전부)"
                : form.sellSizingBasis === "fixed_quantity"
                  ? "몇 주씩 팔까"
                  : "가진 것의 몇 %"
            }
          >
            <input
              className="ds-input"
              type="number"
              min={0}
              disabled={form.sellSizingBasis === "full"}
              value={form.sellSizingValue}
              onChange={(event) =>
                form.setSellSizingValue(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="한도를 무엇으로 잴까" hint="평가금액=지금 가치, 매입금액=산 가격">
            <select
              className="ds-select"
              value={form.positionLimitBasis}
              onChange={(event) =>
                form.setPositionLimitBasis(
                  event.target.value as typeof form.positionLimitBasis,
                )
              }
            >
              <option value="evaluation">평가금액</option>
              <option value="purchase">매입금액</option>
            </select>
          </Field>
          <Field
            label="이 작업에 넣을 총 금액 상한"
            hint={`종목별이 아니라 작업 전체 합계 기준 · ${currencyLabel}`}
          >
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.positionLimitAmount}
              onChange={(event) =>
                form.setPositionLimitAmount(numberValue(event.target.value))
              }
            />
          </Field>
          <Field
            label="이 작업에 넣을 총 비중 상한 (%)"
            hint="총자산 대비. 역시 이 작업 전체 합계 기준입니다"
          >
            <input
              className="ds-input"
              type="number"
              min={0}
              max={100}
              value={form.positionLimitRatioPct}
              onChange={(event) =>
                form.setPositionLimitRatioPct(numberValue(event.target.value))
              }
            />
          </Field>
        </div>
      ) : null}

      {step === 3 ? (
        <div className="ds-grid-3">
          <Field label="일손실 서킷(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.dailyLossLimitPct}
              onChange={(event) =>
                form.setDailyLossLimitPct(numberValue(event.target.value))
              }
            />
            <PortfolioLimitNote policy={effectivePolicy} field="daily_loss_limit_pct" />
          </Field>
          <Field label="최대 낙폭 서킷(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.maxDrawdownLimitPct}
              onChange={(event) =>
                form.setMaxDrawdownLimitPct(numberValue(event.target.value))
              }
            />
            <PortfolioLimitNote policy={effectivePolicy} field="max_drawdown_limit_pct" />
          </Field>
          <Field label="연속 손실 차단(회)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.consecutiveLossLimit}
              onChange={(event) =>
                form.setConsecutiveLossLimit(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="동시 보유 상한">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.maxConcurrentPositions}
              onChange={(event) =>
                form.setMaxConcurrentPositions(numberValue(event.target.value))
              }
            />
            <PortfolioLimitNote policy={effectivePolicy} field="max_open_positions" />
          </Field>
          <Field
            label="최소 현금 유보 비율 (%)"
            hint="총자산 대비 최소 현금 유보 비율 (0이면 미사용, 100 미만)"
          >
            <input
              className="ds-input"
              type="number"
              min={0}
              max={99.9}
              step={0.5}
              value={form.minCashReservePct}
              onChange={(event) =>
                form.setMinCashReservePct(numberValue(event.target.value))
              }
            />
            {validation.minCashReservePct ? (
              <span className="ds-caption" style={{ color: "var(--ds-danger)" }}>
                {validation.minCashReservePct}
              </span>
            ) : null}
            <PortfolioLimitNote policy={effectivePolicy} field="min_cash_reserve_pct" />
          </Field>
          <details style={{ gridColumn: "1 / -1" }}>
            <summary className="ds-data-sm" style={{ cursor: "pointer", fontWeight: 600 }}>고급 리스크 설정 (변동성·비중·상관·거부율·업종 분류)</summary>
            <div className="ds-grid-3" style={{ marginTop: 8 }}>
          <Field label="연율 변동성 목표(%)" hint="0이면 비활성 · 종가 수익률 기준">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.volatilityTargetAnnualPct}
              onChange={(event) =>
                form.setVolatilityTargetAnnualPct(numberValue(event.target.value))
              }
            />
            <PortfolioLimitNote policy={effectivePolicy} field="volatility_target" />
          </Field>
          <Field label="변동성 계산 기간(봉)">
            <input
              className="ds-input"
              type="number"
              min={3}
              value={form.volatilityLookbackBars}
              onChange={(event) =>
                form.setVolatilityLookbackBars(numberValue(event.target.value))
              }
            />
            {describeWatchBotVolatilityLookback(effectivePolicy) ? (
              <span className="ds-caption" style={{ color: "var(--ds-ink-muted)" }}>
                {describeWatchBotVolatilityLookback(effectivePolicy)}
              </span>
            ) : null}
          </Field>
          <Field label="변동성 수량 배수 상한">
            <input
              className="ds-input"
              type="number"
              min={0.01}
              step="0.01"
              value={form.volatilityMaxScale}
              onChange={(event) =>
                form.setVolatilityMaxScale(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="계좌 총보유 비중 상한(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.maxAccountGrossExposurePct}
              onChange={(event) =>
                form.setMaxAccountGrossExposurePct(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="계좌 순보유 비중 상한(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.maxAccountNetExposurePct}
              onChange={(event) =>
                form.setMaxAccountNetExposurePct(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="단일 종목 노출 상한(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.maxSymbolExposurePct}
              onChange={(event) =>
                form.setMaxSymbolExposurePct(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="업종별 보유 비중 상한(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.maxSectorExposurePct}
              onChange={(event) =>
                form.setMaxSectorExposurePct(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="요인별 보유 비중 상한(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.maxFactorExposurePct}
              onChange={(event) =>
                form.setMaxFactorExposurePct(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="종목간 상관 상한" hint="0이면 비활성 · 0~1">
            <input
              className="ds-input"
              type="number"
              min={0}
              max={0.999}
              step="0.01"
              value={form.maxPairCorrelation}
              onChange={(event) =>
                form.setMaxPairCorrelation(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="상관 계산 기간(봉)">
            <input
              className="ds-input"
              type="number"
              min={3}
              value={form.correlationLookbackBars}
              onChange={(event) =>
                form.setCorrelationLookbackBars(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="전략의 종목별 하루 매수 횟수">
            <span className="ds-caption">{dailyBuyLimit === undefined ? "전략 확인 중" : dailyBuyLimit === null ? "제한 없음" : `${dailyBuyLimit}회`} · 전략에서 설정</span>
          </Field>
          <Field label="주문 거부율 차단(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              max={100}
              value={form.rejectionRateLimitPct}
              onChange={(event) =>
                form.setRejectionRateLimitPct(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="거부율 계산 주문 수(건)">
            <input
              className="ds-input"
              type="number"
              min={2}
              value={form.rejectionWindowOrders}
              onChange={(event) =>
                form.setRejectionWindowOrders(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="거부율 최소 표본(건)">
            <input
              className="ds-input"
              type="number"
              min={1}
              value={form.rejectionMinSamples}
              onChange={(event) =>
                form.setRejectionMinSamples(numberValue(event.target.value))
              }
            />
          </Field>
          <div style={{ gridColumn: "1 / -1" }}>
            <Field
              label="종목별 업종"
              hint="한 줄에 하나씩 「종목코드 업종」 (예: 005930 반도체). 업종별 비중 한도를 쓸 때만 필요합니다."
            >
              <textarea
                className="ds-input"
                rows={4}
                spellCheck={false}
                placeholder={"예: 005930 반도체"}
                value={sectorText}
                onChange={(event) => {
                  setSectorText(event.target.value);
                  form.setRiskClassificationsJson(
                    linesToClassifications(event.target.value, form.riskClassificationsJson),
                  );
                }}
              />
            </Field>
          </div>
            </div>
          </details>
          <div className="ds-card" style={{ gridColumn: "1 / -1" }}>
            <div className="ds-card-head">
              <div><strong>장기 보유 관리</strong><p className="ds-caption">투자 근거·목표·보유 기간·배당을 설정합니다.</p></div>
            </div>
            <div className="ds-grid-3">
              <Field label="장기 투자 근거">
                <input className="ds-input" value={form.longTermThesis} onChange={(event) => form.setLongTermThesis(event.target.value)} placeholder="예: ROIC 유지와 현금흐름 성장" />
              </Field>
              <Field label={`장기 목표가 (${currencyLabel})`}>
                <input className="ds-input" type="number" min={0} value={form.longTermTargetPrice} onChange={(event) => form.setLongTermTargetPrice(numberValue(event.target.value))} />
              </Field>
              <Field label="보유 기한">
                <input className="ds-input" type="date" value={form.longTermHorizonDate} onChange={(event) => form.setLongTermHorizonDate(event.target.value)} />
              </Field>
              <Field label="악화 감시 재무지표" hint="예: 자기자본이익률, 영업이익률">
                <input className="ds-input" value={form.longTermFundamentalMetric.replace(/^roe$/, "자기자본이익률").replace(/^operating_margin$/, "영업이익률")} onChange={(event) => form.setLongTermFundamentalMetric(event.target.value.replace(/^자기자본이익률$/, "roe").replace(/^영업이익률$/, "operating_margin"))} />
              </Field>
              <Field label="기준값 / 허용 훼손(%)">
                <div className="ds-row">
                  <input className="ds-input" type="number" aria-label="재무지표 기준값" value={form.longTermFundamentalBaseline} onChange={(event) => form.setLongTermFundamentalBaseline(numberValue(event.target.value))} />
                  <input className="ds-input" type="number" min={0} aria-label="허용 훼손(%)" value={form.longTermMaxDeteriorationPct} onChange={(event) => form.setLongTermMaxDeteriorationPct(numberValue(event.target.value))} />
                </div>
              </Field>
              <Field label="예상 배당 / 세율(%)">
                <div className="ds-row">
                  <input className="ds-input" type="number" min={0} aria-label="예상 배당(%)" value={form.expectedDividendYieldPct} onChange={(event) => form.setExpectedDividendYieldPct(numberValue(event.target.value))} />
                  <input className="ds-input" type="number" min={0} max={100} aria-label="배당 세율(%)" value={form.dividendTaxRatePct} onChange={(event) => form.setDividendTaxRatePct(numberValue(event.target.value))} />
                </div>
              </Field>
            </div>
          </div>
          <Field label="보호 손절가" hint={currencyLabel}>
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.protectiveStopPrice}
              onChange={(event) =>
                form.setProtectiveStopPrice(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="보호 익절가" hint={currencyLabel}>
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.protectiveTakeProfitPrice}
              onChange={(event) =>
                form.setProtectiveTakeProfitPrice(
                  numberValue(event.target.value),
                )
              }
            />
          </Field>
          <Field label="진입 허용 시작" hint={`${marketTimeZoneLabel} · 비우면 전략 기본값 따름`}>
            <input
              className="ds-input"
              placeholder="09:05"
              value={form.entryAllowedAfterHhmm}
              onChange={(event) =>
                form.setEntryAllowedAfterHhmm(event.target.value)
              }
            />
          </Field>
          <Field label="진입 허용 마감" hint={`${marketTimeZoneLabel} · 비우면 전략 기본값 따름`}>
            <input
              className="ds-input"
              placeholder="15:10"
              value={form.entryAllowedBeforeHhmm}
              onChange={(event) =>
                form.setEntryAllowedBeforeHhmm(event.target.value)
              }
            />
            <EffectiveNote policy={effectivePolicy} pick={(t) => t.entryWindow} />
          </Field>
          <Field label="강제 청산 시각" hint={`${marketTimeZoneLabel} · 비우면 전략 기본값 따름`}>
            <input
              className="ds-input"
              placeholder="15:15"
              value={form.forceExitAtHhmm}
              onChange={(event) => form.setForceExitAtHhmm(event.target.value)}
            />
            <EffectiveNote policy={effectivePolicy} pick={(t) => t.forceExit} />
          </Field>
          <Field label="오버나잇 보유">
            <select
              className="ds-select"
              value={
                form.allowOvernight === null
                  ? "strategy_default"
                  : form.allowOvernight
                    ? "allow"
                    : "deny"
              }
              onChange={(event) =>
                form.setAllowOvernight(
                  event.target.value === "strategy_default"
                    ? null
                    : event.target.value === "allow",
                )
              }
            >
              <option value="strategy_default">전략 기본값 따름</option>
              <option value="allow">허용</option>
              <option value="deny">허용 안 함(강제 청산)</option>
            </select>
            <EffectiveNote policy={effectivePolicy} pick={(t) => t.overnight} />
          </Field>
          {executionCapabilities?.broker_stop === true ? (
            <Check
              checked={form.useBrokerStop}
              onChange={form.setUseBrokerStop}
              label="증권사 보호 주문 사용"
            />
          ) : executionCapabilities ? (
            <div className="ds-data-sm ds-muted">
              증권사 보호 주문은 이 증권사·시장 조합에서 지원하지 않아 사용할 수 없습니다(감시형 손절만 사용).
            </div>
          ) : null}
          {executionCapabilities?.broker_stop === true && form.useBrokerStop ? (
            <>
              <div className="ds-data-sm ds-muted" data-testid="broker-stop-derivation-notice">
                {brokerStopDerivationNotice(form.useBrokerStop, form.protectiveStopPrice)}
              </div>
              <Field label="증권사 손절 슬리피지 여유(%)" hint="비움 = 0%(지정가=트리거) · 0~10">
                <input
                  className="ds-input"
                  type="number"
                  min={0}
                  max={10}
                  step={0.1}
                  aria-label="증권사 손절 슬리피지 여유(%)"
                  value={form.brokerStopSlippagePct ?? ""}
                  placeholder="0"
                  onChange={(event) =>
                    form.setBrokerStopSlippagePct(optionalNumberValue(event.target.value))
                  }
                />
              </Field>
              <Check
                checked={form.brokerStopTrailingRatchet}
                onChange={form.setBrokerStopTrailingRatchet}
                label="증권사 추적 상향 갱신 (정정 TR 미사용 · 취소→대사 확정→재등록 체인)"
              />
            </>
          ) : null}
        </div>
      ) : null}

      {step === 4 ? (
        <div className="ds-grid-3">
          <Field label="가상 시작 자산" hint={currencyLabel}>
            <input
              className="ds-input"
              type="number"
              min={1}
              value={form.paperStartingCash}
              onChange={(event) =>
                form.setPaperStartingCash(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="수수료율(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              step="0.001"
              value={form.commissionRatePct ?? ""}
              placeholder="기본 요율"
              onChange={(event) =>
                form.setCommissionRatePct(optionalNumberValue(event.target.value))
              }
            />
          </Field>
          <Field label="거래세율(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              step="0.001"
              value={form.taxRatePct ?? ""}
              placeholder="기본 요율"
              onChange={(event) =>
                form.setTaxRatePct(optionalNumberValue(event.target.value))
              }
            />
          </Field>
          <Field label="슬리피지율(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              step="0.001"
              value={form.slippageRatePct ?? ""}
              placeholder="0"
              onChange={(event) =>
                form.setSlippageRatePct(optionalNumberValue(event.target.value))
              }
            />
          </Field>
          <Field label="주문 가격">
            <select
              className="ds-select"
              value={form.orderPriceType}
              onChange={(event) =>
                form.setOrderPriceType(
                  event.target.value as typeof form.orderPriceType,
                )
              }
            >
              <option value="market">시장가</option>
              <option value="limit">체결 우선 지정가</option>
            </select>
          </Field>
          <Field label="실주문 승인">
            <select
              className="ds-select"
              value={form.approvalMode}
              onChange={(event) =>
                form.setApprovalMode(
                  event.target.value as typeof form.approvalMode,
                )
              }
            >
              <option value="manual">후보마다 수동 승인</option>
              <option value="automatic">조건 충족 시 자동 승인</option>
            </select>
          </Field>
          {form.approvalMode === "manual" && (
            <div style={{ gridColumn: "1 / -1" }}>
              <label className="ds-row" style={{ gap: 8 }}>
                <input
                  type="checkbox"
                  checked={form.allowAutoProtectiveExit}
                  onChange={(event) =>
                    form.setAllowAutoProtectiveExit(event.target.checked)
                  }
                />
                <span>보호 청산은 승인 없이 자동 실행 (손절·추적·본전·시간청산)</span>
              </label>
              {form.allowAutoProtectiveExit && (
                <div role="alert" className="ds-alert ds-alert--warning" style={{ marginTop: 6 }}>
                  주의: 수동 승인 모드이지만 손절·추적손절·이익보호·본전·시간청산 등 하드 보호 청산은 사용자 승인 없이 즉시 실주문이 전송됩니다. 신규 매수·일반 매도·익절 목표가 매도는 계속 승인을 기다립니다.
                </div>
              )}
            </div>
          )}
          <details style={{ gridColumn: "1 / -1" }}>
            <summary className="ds-data-sm" style={{ cursor: "pointer", fontWeight: 600 }}>고급 주문 설정 (기본값으로 충분합니다)</summary>
            <div className="ds-grid-3" style={{ marginTop: 8 }}>
          <Field label="지정가 슬리피지 캡(%)">
            <input
              className="ds-input"
              type="number"
              min={0}
              disabled={form.orderPriceType !== "limit"}
              value={form.limitSlippageCapPct}
              onChange={(event) =>
                form.setLimitSlippageCapPct(numberValue(event.target.value))
              }
            />
          </Field>
          {executionError ? <p role="alert">{executionError}</p> : null}
          {executionCapabilities?.cancel ? <>
          <Field
            label="지정가 미체결 대기 시간(초)"
            hint="0이면 미사용. 취소 후 실행 조건을 다시 확인합니다."
          >
            <input
              className="ds-input"
              type="number"
              min={0}
              disabled={form.orderPriceType !== "limit"}
              value={form.limitTimeoutSeconds}
              onChange={(event) =>
                form.setLimitTimeoutSeconds(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="부분체결 잔량 정책">
            <select
              className="ds-select"
              disabled={form.orderPriceType !== "limit"}
              value={form.partialFillPolicy}
              onChange={(event) =>
                form.setPartialFillPolicy(
                  event.target.value as typeof form.partialFillPolicy,
                )
              }
            >
              <option value="keep">체결분 유지·잔량 취소</option>
              <option value="cancel_remaining">잔량 취소·종결</option>
              <option value="replace_remaining">잔량 제한 재주문</option>
            </select>
          </Field>
          <Field label="최대 취소·재주문 횟수">
            <input
              className="ds-input"
              type="number"
              min={form.partialFillPolicy === "replace_remaining" ? 1 : 0}
              max={3}
              disabled={
                form.orderPriceType !== "limit" ||
                form.partialFillPolicy !== "replace_remaining"
              }
              value={form.maxCancelReplace}
              onChange={(event) =>
                form.setMaxCancelReplace(numberValue(event.target.value))
              }
            />
          </Field>
          </> : null}
          {executionCapabilities?.slicing ? <>
          <Field label="분할 실행">
            <select
              className="ds-select"
              value={form.slicingMode}
              onChange={(event) =>
                form.setSlicingMode(
                  event.target.value as typeof form.slicingMode,
                )
              }
            >
              <option value="">분할 없음</option>
              <option value="twap">시간 분할</option>
              <option value="participation">호가 참여율</option>
            </select>
          </Field>
          <Field label="분할 횟수 / 간격(초)">
            <div className="ds-row">
              <input
                className="ds-input"
                type="number"
                min={2}
                max={20}
                aria-label="분할 횟수"
                disabled={!form.slicingMode}
                value={form.sliceCount}
                onChange={(event) =>
                  form.setSliceCount(numberValue(event.target.value))
                }
              />
              <input
                className="ds-input"
                type="number"
                min={30}
                aria-label="분할 간격(초)"
                disabled={!form.slicingMode}
                value={form.sliceIntervalSeconds}
                onChange={(event) =>
                  form.setSliceIntervalSeconds(numberValue(event.target.value))
                }
              />
            </div>
          </Field>
          <Field label="호가 잔량 참여 상한(%)">
            <input
              className="ds-input"
              type="number"
              min={0.1}
              max={100}
              step={0.1}
              disabled={form.slicingMode !== "participation"}
              value={form.maxBookParticipationPct}
              onChange={(event) =>
                form.setMaxBookParticipationPct(numberValue(event.target.value))
              }
            />
          </Field>
          </> : null}
          {executionVenues.length > 0 ? (
          <Field
            label="주문 거래소"
            hint={executionVenues.length >= 2 ? "양쪽 거래소의 최신 호가에 수수료를 반영해 유리한 가격을 선택합니다." : undefined}
          >
            <select
              className="ds-select"
              value={form.venueRouting}
              onChange={(event) =>
                form.setVenueRouting(
                  event.target.value as typeof form.venueRouting,
                )
              }
            >
              <option value="selected_session">선택 세션 고정</option>
              <option value="fixed">거래소 한 곳에 고정</option>
              {executionVenues.length >= 2 ? <option value="best_explicit">{executionVenues.join("·")} 중 유리한 쪽 선택</option> : null}
            </select>
          </Field>
          ) : null}
          {executionVenues.length > 0 && (form.venueRouting === "fixed" || form.venueRouting === "best_explicit") ? <label className="ds-stack"><span>{form.venueRouting === "fixed" ? "고정 거래소" : "호가 비교 불가 시 거래소"}</span><select className="ds-select" value={form.venueRouting === "fixed" ? form.fixedVenue : form.fallbackVenue} onChange={(event) => { const value = event.target.value as "" | "KRX" | "NXT"; if (form.venueRouting === "fixed") form.setFixedVenue(value); else form.setFallbackVenue(value); }}><option value="">선택 필요</option>{executionVenues.map(venue => <option key={venue} value={venue}>{venue}</option>)}</select></label> : null}
          {form.venueRouting === "best_explicit" && executionVenues.length >= 2 ? (
            <Field label="KRX / NXT 수수료(0.01% 단위)">
              <div className="ds-row">
                <input className="ds-input" type="number" min={0} step={0.001} aria-label="KRX 수수료(0.01% 단위)" value={form.krxFeeBps ?? ""} placeholder="기본 요율" onChange={(event) => form.setKrxFeeBps(optionalNumberValue(event.target.value))} />
                <input className="ds-input" type="number" min={0} step={0.001} aria-label="NXT 수수료(0.01% 단위)" value={form.nxtFeeBps ?? ""} placeholder="기본 요율" onChange={(event) => form.setNxtFeeBps(optionalNumberValue(event.target.value))} />
              </div>
            </Field>
          ) : null}
            </div>
          </details>
          <Field label="쿨다운(초)">
            <input
              className="ds-input"
              type="number"
              min={0}
              value={form.cooldownSeconds}
              onChange={(event) =>
                form.setCooldownSeconds(numberValue(event.target.value))
              }
            />
          </Field>
          <Field label="리밸런싱">
            <select
              className="ds-select"
              value={form.rebalanceCadence}
              onChange={(event) =>
                form.setRebalanceCadence(
                  event.target.value as typeof form.rebalanceCadence,
                )
              }
            >
              <option value="">연속</option>
              <option value="weekly">주간</option>
              <option value="monthly">월간</option>
              <option value="quarterly">분기</option>
            </select>
          </Field>
          <Check
            checked={form.autoSell}
            onChange={form.setAutoSell}
            label="매도 신호 자동 청산 허용"
          />
        </div>
      ) : null}

      {step === 5 ? (
        <div style={{ display: "grid", gap: "var(--ds-space-sm)" }}>
          <div className="ds-grid-4">
            <div className="ds-stat">
              <span className="ds-stat-label">작업</span>
              <strong>{form.jobName || "—"}</strong>
            </div>
            <div className="ds-stat">
              <span className="ds-stat-label">전략</span>
              <strong>{strategy ? strategy.source === "local" || strategy.isLocal ? strategy.name : watchBotStrategyName(strategy.name) : "—"}</strong>
              <span className="ds-caption">
                {triggerDefinitions.map((definition) => definition.label).join(" · ") || "—"}
              </span>
            </div>
            <div className="ds-stat">
              <span className="ds-stat-label">종목</span>
              <strong>{form.stocks.length}개</strong>
            </div>
            <div className="ds-stat">
              <span className="ds-stat-label">매매 구분</span>
              <strong>{kind === "live-order" ? "실전" : "모의"}</strong>
            </div>
          </div>
          <div className="ds-card">
            <div className="ds-card-head">
              <strong>평가 시점</strong>
              <span className="ds-caption">
                {kind === "live-order" ? `${providerLabel} · ${profileLabel}` : "모의 작업(실제 주문 없음)"} · {form.marketSession || "대상 세션 미선택 (2단계에서 선택)"}
              </span>
            </div>
            {sourceDescriptions.length === 0 ? (
              <p className="ds-caption">설정한 주기로 평가합니다.</p>
            ) : (
              sourceDescriptions.map((description) => (
                <p key={description} className="ds-data-sm">• {watchBotFormMessage(description)}</p>
              ))
            )}
          </div>
          {shownBlockReasons.length > 0 ? (
            <div
              className="ds-card"
              style={{ borderColor: "var(--ds-danger)", color: "var(--ds-danger)" }}
            >
              <strong>즉시 실행할 수 없습니다.</strong>
              {kind === "dry-run" && hasLiveOnlyTrigger ? (
                <p className="ds-data-sm">저장은 가능하며 시작·활성화만 차단됩니다.</p>
              ) : null}
              {shownBlockReasons.map((reason) => (
                <p key={reason} className="ds-data-sm">• {watchBotFormMessage(reason)}</p>
              ))}
            </div>
          ) : null}
          {Object.values(validation).length > 0 ? (
            <div
              className="ds-card"
              style={{
                borderColor: "var(--ds-danger)",
                color: "var(--ds-danger)",
              }}
            >
              {Object.values(validation).map((message) => (
                <p key={message}>• {watchBotFormMessage(message)}</p>
              ))}
            </div>
          ) : null}
          {warnings.length > 0 ? (
            <div
              className="ds-card"
              style={{ borderColor: "var(--ds-warning)" }}
            >
              {warnings.map((warning) => (
                <p key={warning.key} className="ds-data-sm">
                  ⚠ {watchBotFormMessage(warning.message)}
                </p>
              ))}
            </div>
          ) : null}
          <Check
            checked={runAfterSave}
            onChange={setRunAfterSave}
            label="저장 후 즉시 시작·실행"
            disabled={(kind === "live-order" && !liveOrders.enabled) || (!runAfterSave && runtimeBlockReasons.length > 0)}
          />
          {kind === "live-order" && liveOrders.message ? <p className="ds-hint" role="status">{liveOrders.message}</p> : null}
          {kind === "live-order" ? (
            <div
              className="ds-card"
              style={{ borderColor: "var(--ds-danger)" }}
            >
              <Check
                checked={liveConfirmed}
                onChange={onLiveConfirmed}
                label="실계좌 작업임을 확인했습니다"
              />
            </div>
          ) : null}
        </div>
      ) : null}

      {step === 0 ? (
        <p className="ds-caption">{availableDailyBars === undefined
          ? watchBotDailyBarHint()
          : Object.values(availableDailyBars).filter((count) => count !== undefined).map((count) => watchBotDailyBarHint(count)).join(" · ") || watchBotDailyBarHint()}</p>
      ) : null}
      {periodErrors.length > 0 && (
        <div role="alert" className="ds-card ds-data-sm" style={{ color: "var(--ds-danger)" }}>
          {periodErrors.map((message) => <p key={message}>{message}</p>)}
        </div>
      )}
      {localError ? (
        <div
          className="ds-card ds-data-sm"
          style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)" }}
        >
          {localError}
        </div>
      ) : null}
      <div className="ds-row" style={{ justifyContent: "space-between" }}>
        <button
          type="button"
          className="ds-btn ds-btn--utility"
          onClick={onCancel}
        >
          취소
        </button>
        <div className="ds-row">
          <button
            type="button"
            className="ds-btn ds-btn--utility"
            disabled={step === 0}
            style={
              step === 0
                ? {
                    opacity: 0.78,
                    color: "var(--ds-ink-secondary)",
                    borderColor: "var(--ds-hairline-strong)",
                    cursor: "not-allowed",
                  }
                : undefined
            }
            onClick={() => setStep((current) => Math.max(0, current - 1))}
          >
            이전
          </button>
          {step < STEPS.length - 1 ? (
            <button
              type="button"
              className="ds-btn ds-btn--primary"
              onClick={() => {
                if (step === 0 && (!form.jobName.trim() || !strategy)) {
                  setLocalError(
                    !form.jobName.trim()
                      ? "작업 이름을 입력해 주세요."
                      : "전략을 선택해 주세요.",
                  );
                  return;
                }
                setLocalError("");
                setStep((current) => Math.min(STEPS.length - 1, current + 1));
              }}
            >
              다음
            </button>
          ) : (
            <button
              type="button"
              className="ds-btn ds-btn--primary"
              disabled={
                busy ||
                (kind === "live-order" && Boolean(runAfterSave || config?.enabled) && !liveOrders.enabled) ||
                (runAfterSave && runtimeBlockReasons.length > 0)
              }
              onClick={() => void submit()}
            >
              {busy ? <Loader2 className="ds-icon ds-icon--sm" /> : null}
              {runAfterSave ? "저장 후 즉시 시작" : "저장"}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
