"use client";

import { screenErrorMessage, screenText } from "@/lib/api/client";
import { useState, useCallback, useEffect } from "react";
import {
  STRATEGY_TIMEFRAME_OPTIONS,
  normalizeStrategyTimeframe,
} from "@/generated/frontend-shared/strategy/strategy-timeframes";
import {
  listStrategies,
  listStrategyTemplates,
  executeStrategy,
} from "@/lib/api";
import { storedStrategyForExecution } from "@/lib/builder/execution";
import { loadAllStrategies } from "@/lib/builder/storage";
import type {
  CanonicalStrategyTimeframe,
  StrategyInfo,
  SignalResult,
  LogEntry,
  StrategyTimeframe,
} from "@/types/signal";
import type { StoredStrategy } from "@/types/builder";

interface UseStrategyExecutorResult {
  strategies: StrategyInfo[];
  selectedStrategy: StrategyInfo | null;
  params: Record<string, number | string>;
  signals: SignalResult[];
  logs: LogEntry[];
  isLoading: boolean;
  isExecuting: boolean;
  error: string | null;
  loadStrategies: () => Promise<void>;
  selectStrategy: (strategy: StrategyInfo | null) => void;
  setParam: (name: string, value: number | string) => void;
  execute: (
    stocks: string[],
    signalTimeframe?: StrategyTimeframe,
  ) => Promise<SignalResult[]>;
  clearSignals: () => void;
}

function resolveRecommendedTimeframe(
  timeframe: string | undefined,
): CanonicalStrategyTimeframe | undefined {
  if (!timeframe) return undefined;
  if (timeframe !== "daily" && !STRATEGY_TIMEFRAME_OPTIONS.some((option) => option.value === timeframe)) {
    return undefined;
  }
  return normalizeStrategyTimeframe(timeframe);
}

export function useStrategyExecutor(): UseStrategyExecutorResult {
  const [strategies, setStrategies] = useState<StrategyInfo[]>([]);
  const [selectedStrategy, setSelectedStrategy] = useState<StrategyInfo | null>(
    null,
  );
  const [params, setParams] = useState<Record<string, number | string>>({});
  const [signals, setSignals] = useState<SignalResult[]>([]);
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [isLoading, setIsLoading] = useState(false);
  const [isExecuting, setIsExecuting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const loadStrategies = useCallback(async () => {
    setIsLoading(true);
    setError(null);

    try {
      // 백엔드 전략 로드
      const response = await listStrategies();
      const backendStrategies: StrategyInfo[] = response.strategies || [];

      // 템플릿 메타나 브라우저 로컬 저장소 한쪽이 실패해도 백엔드 전략
      // 카탈로그 전체를 숨기지 않는다. 워치봇 생성 폼은 기본 전략만으로도
      // 안전하게 계속 편집할 수 있어야 한다.
      const templateSummaries = await listStrategyTemplates().catch(() => ({
        success: false,
        data: [],
        total: 0,
        templates: [],
      }));
      const templates =
        templateSummaries.templates || templateSummaries.data || [];
      const templateMetaById = new Map(
        templates.map((template) => [template.id, template] as const),
      );
      const enrichedBackendStrategies: StrategyInfo[] = backendStrategies.map(
        (strategy) => {
          const templateMeta = templateMetaById.get(strategy.id);
          if (!templateMeta) {
            return {
              ...strategy,
              source: "backend" as const,
            };
          }
          return {
            ...strategy,
            description: templateMeta.description || strategy.description,
            category: templateMeta.category || strategy.category,
            tags: templateMeta.tags || [],
            recommended_timeframe:
              resolveRecommendedTimeframe(templateMeta.recommended_timeframe) ??
              resolveRecommendedTimeframe(strategy.recommended_timeframe),
            watchbot_defaults:
              templateMeta.watchbot_defaults || strategy.watchbot_defaults,
            risk_defaults: templateMeta.risk_defaults || strategy.risk_defaults,
            execution_cost_defaults:
              templateMeta.execution_cost_defaults ||
              strategy.execution_cost_defaults,
            source: "template" as const,
          };
        },
      );

      // IndexedDB가 잠기거나 마이그레이션 중이어도 네트워크 카탈로그는 즉시
      // 노출한다. 로컬 전략 로드는 그 뒤에 점진적으로 합친다.
      setStrategies(enrichedBackendStrategies);

      // 로컬 전략 로드 및 변환 (서버 .kis.yaml 로 승격된 동일 ID는 중복 노출하지 않는다)
      const localStrategies: StoredStrategy[] = await loadAllStrategies().catch(
        () => [],
      );
      const backendIds = new Set(enrichedBackendStrategies.map((strategy) => strategy.id));
      const convertedLocalStrategies = localStrategies
        .filter((strategy) => !backendIds.has(strategy.id))
        .map(storedStrategyForExecution);

      // 백엔드 전략 + 미승격 레거시 전략 합침
      setStrategies([
        ...enrichedBackendStrategies,
        ...convertedLocalStrategies,
      ]);
    } catch (err) {
      const message = screenErrorMessage(err, "전략 목록 조회 실패");
      setError(message);
    } finally {
      setIsLoading(false);
    }
  }, []);

  const selectStrategy = useCallback((strategy: StrategyInfo | null) => {
    setSelectedStrategy(strategy);
    setSignals([]);
    setLogs([]);

    // Initialize params with defaults
    if (strategy) {
      const defaultParams: Record<string, number | string> = {};
      for (const param of strategy.params) {
        defaultParams[param.name] = param.default;
      }
      setParams(defaultParams);
    } else {
      setParams({});
    }
  }, []);

  const setParam = useCallback((name: string, value: number | string) => {
    setParams((prev) => ({
      ...prev,
      [name]: value,
    }));
  }, []);

  const execute = useCallback(
    async (
      stocks: string[],
      signalTimeframe: StrategyTimeframe = "1d",
    ): Promise<SignalResult[]> => {
      if (!selectedStrategy) {
        setError("전략을 선택해주세요");
        return [];
      }

      if (stocks.length === 0) {
        setError("종목을 입력해주세요");
        return [];
      }

      setIsExecuting(true);
      setError(null);
      setSignals([]);
      setLogs([]);

      try {
        // 로컬(workspace) 전략만 builder_state를 사용하고,
        // preset/backend 전략은 strategy_id + params 경로를 사용한다.
        const response = await executeStrategy(
          selectedStrategy.id,
          stocks,
          params,
          selectedStrategy.source === "local" || selectedStrategy.isLocal
            ? selectedStrategy.builder_state
            : undefined,
          signalTimeframe,
        );
        const nextResults = Array.isArray(response.results)
          ? response.results
          : [];
        const nextLogs = Array.isArray(response.logs) ? response.logs : [];

        if (response.status === "success") {
          setSignals(nextResults);
          setLogs(nextLogs);
          return nextResults;
        } else {
          setError(screenText(response.message, "전략 실행 실패"));
          setLogs(nextLogs);
          return [];
        }
      } catch (err) {
        const message = screenErrorMessage(err, "전략 실행 실패");
        setError(message);
        return [];
      } finally {
        setIsExecuting(false);
      }
    },
    [selectedStrategy, params],
  );

  const clearSignals = useCallback(() => {
    setSignals([]);
    setLogs([]);
  }, []);

  // Load strategies on mount
  useEffect(() => {
    loadStrategies();
  }, [loadStrategies]);

  return {
    strategies,
    selectedStrategy,
    params,
    signals,
    logs,
    isLoading,
    isExecuting,
    error,
    loadStrategies,
    selectStrategy,
    setParam,
    execute,
    clearSignals,
  };
}

export default useStrategyExecutor;
