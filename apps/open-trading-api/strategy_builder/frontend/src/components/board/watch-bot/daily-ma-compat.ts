import yaml from "js-yaml";
import type { KisStrategyFile } from "../../../types/file";
import { parseYamlToBuilderState } from "../../../lib/builder/yamlImporter";
// SW-P17 6b27c6e1 compatibility subset. Remove on integration and import shared functions.
import type { BuilderIndicator, BuilderState } from "@/types/builder";
import { getIndicatorById } from "../../../lib/builder/constants";

type SeriesContext = Pick<BuilderState, "entry" | "trading" | "exit"> & {
  algorithm?: Pick<BuilderState["algorithm"], "graph">;
};
type ValidationSource = "builder_state" | "server_yaml";

// Counts for the current execution's eligible daily series only: graph node id,
// or indicator alias for server legacy YAML. Missing is unknown, never zero.
// The caller must discard counts when symbol/session/strategy/request changes.
export type DailyMovingAverageBarCounts = Readonly<Record<string, number | undefined>>;

export function dailyMovingAveragePeriodError(period: number, availableBars?: number): string | undefined {
  if (!Number.isSafeInteger(period) || period < 1) return "기간은 1 이상의 정수여야 합니다";
  if (availableBars === undefined) return undefined; // Save-time validation; execution is final.
  if (!Number.isSafeInteger(availableBars) || availableBars < 0) return "확보 봉 수 미확인";
  return period > availableBars ? `봉 부족(확보 ${availableBars}봉)` : undefined;
}

// graph_runtime/model.rs::normalize_series_timeframe (context uses the base).
export function normalizeSeriesTimeframe(timeframe: unknown, baseTimeframe: string): string {
  const raw = typeof timeframe === "string" ? timeframe.trim().toLowerCase() : "";
  if (!raw || raw === "context") return baseTimeframe.trim().toLowerCase();
  if (["d", "daily", "day"].includes(raw)) return "1d";
  if (["w", "weekly", "week"].includes(raw)) return "1w";
  if (["m", "monthly", "month", "mo"].includes(raw)) return "1mo";
  if (["y", "yearly", "year"].includes(raw)) return "1y";
  return raw === "1h" ? "60m" : raw;
}

export function isDaily(timeframe: unknown, baseTimeframe: string): boolean {
  return normalizeSeriesTimeframe(timeframe, baseTimeframe) === "1d";
}

export function legacyIndicatorTimeframe(indicator: BuilderIndicator, state: SeriesContext): string | undefined {
  // Rust collect_legacy_indicator_metadata merges only non-empty explicit
  // values, rejects conflicts before normalization, then resolves the node once.
  let timeframe: string | undefined;
  for (const group of [state.entry, state.trading, state.exit]) {
    for (const condition of group?.conditions ?? []) {
      for (const operand of [condition.left, condition.right]) {
        if (operand.type === "indicator" && operand.indicatorAlias === indicator.alias) {
          const next = (condition.sourceSeriesTimeframe ??
            condition.candleScope?.timeframe ?? operand.seriesTimeframe)?.trim();
          if (!next) continue;
          if (timeframe !== undefined && timeframe !== next) {
            throw new Error(`legacy indicator alias \`${indicator.alias}\` is used with conflicting series_timeframe: \`${timeframe}\` vs \`${next}\``);
          }
          timeframe = next;
        }
      }
    }
  }
  return timeframe;
}

export function movingAverageValidationErrors(state: BuilderState, baseTimeframe = state.signalTimeframe ?? "1d", runtimeParams: Record<string, number | string> = {}, source: ValidationSource = "builder_state", availableBars?: DailyMovingAverageBarCounts): string[] {
  const errors: string[] = [];
  const defaults = { ...Object.fromEntries(state.algorithm.runtimeParams.map((param) => [param.name, param.defaultValue])), ...runtimeParams };
  // For server stage/legacy YAML, Rust derives the indicator's
  // timeframe from its conditions. Imported builder_state sends the UI graph.
  if (source === "server_yaml" && state.algorithm.builderMode === "stage_builder") {
    for (const declared of state.indicators) {
      // P6 keeps references in the editable document; resolve only for validation.
      const indicator = { ...declared, indicatorId: declared.indicatorId.startsWith("$")
        ? String(defaults[declared.indicatorId.replace(/^\$(?:params\.)?/, "")]) : declared.indicatorId };
      if (getIndicatorById(indicator.indicatorId)?.category !== "moving_average") continue;
      if (!isDaily(legacyIndicatorTimeframe(indicator, state), baseTimeframe)) continue;
      const raw = indicator.params.period ?? getIndicatorById(indicator.indicatorId)?.params.find((param) => param.name === "period")?.default;
      const period = Number(typeof raw === "string" && raw.startsWith("$")
        ? defaults[raw.replace(/^\$(?:params\.)?/, "")] : raw);
      const count = availableBars?.[indicator.alias];
      const error = availableBars && count === undefined ? "확보 봉 수 미확인"
        : dailyMovingAveragePeriodError(period, count);
      if (error) errors.push(`${indicator.displayName || indicator.alias}: ${error}`);
    }
  } else {
    // All builder_state modes execute the indicator graph.
    for (const node of state.algorithm.graph.nodes) {
      const data = node.data;
      const indicatorId = typeof data?.indicator_id === "string" && data.indicator_id.startsWith("$")
        ? String(defaults[data.indicator_id.replace(/^\$(?:params\.)?/, "")]) : data?.indicator_id;
      if (node.kind !== "indicator" || !data || typeof indicatorId !== "string" ||
          getIndicatorById(indicatorId)?.category !== "moving_average" ||
          !isDaily(data.series_timeframe, baseTimeframe)) continue;
      const raw = (data.params as Record<string, unknown> | undefined)?.period ?? getIndicatorById(indicatorId)?.params.find((param) => param.name === "period")?.default;
      const period = Number(typeof raw === "string" && raw.startsWith("$")
        ? defaults[raw.replace(/^\$(?:params\.)?/, "")] : raw);
      const count = availableBars?.[node.id];
      const error = availableBars && count === undefined ? "확보 봉 수 미확인"
        : dailyMovingAveragePeriodError(period, count);
      if (error) errors.push(`${node.title || node.id}: ${error}`);
    }
  }
  return errors;
}

export function movingAverageRuntimeParamLimits(yamlString: string, runtimeParams: Record<string, number | string>, baseTimeframe: string, availableBars?: DailyMovingAverageBarCounts): Record<string, number> {
  const parsed = yaml.load(yamlString) as KisStrategyFile;
  const { state } = parseYamlToBuilderState(yamlString, runtimeParams);
  const defaults = { ...Object.fromEntries(Object.entries(parsed.strategy?.params ?? {}).map(([name, def]) => [name, def.default])), ...runtimeParams };
  const limits: Record<string, number> = {};
  const add = (raw: unknown, count: number | undefined) => {
    if (count !== undefined && Number.isSafeInteger(count) && count >= 0 && typeof raw === "string" && raw.startsWith("$")) {
      const name = raw.replace(/^\$(?:params\.)?/, "");
      limits[name] = Math.min(limits[name] ?? count, count);
    }
  };
  if (state.algorithm.builderMode === "stage_builder") {
    (parsed.strategy.indicators ?? []).forEach((indicator, index) => {
      const declared = state.indicators[index];
      const resolved = declared && { ...declared, indicatorId: declared.indicatorId.startsWith("$")
        ? String(defaults[declared.indicatorId.replace(/^\$(?:params\.)?/, "")]) : declared.indicatorId };
      add(indicator.params?.period, resolved &&
        getIndicatorById(resolved.indicatorId)?.category === "moving_average" &&
        isDaily(legacyIndicatorTimeframe(resolved, state), baseTimeframe)
          ? availableBars?.[resolved.alias] : undefined);
    });
  } else {
    for (const node of state.algorithm.graph.nodes) {
      const data = node.data;
      const rawId = data?.indicator_id;
      const id = typeof rawId === "string" && rawId.startsWith("$")
        ? String(defaults[rawId.replace(/^\$(?:params\.)?/, "")]) : rawId;
      add((data?.params as Record<string, unknown> | undefined)?.period,
        node.kind === "indicator" && typeof id === "string" &&
        getIndicatorById(id)?.category === "moving_average" && isDaily(data?.series_timeframe, baseTimeframe)
          ? availableBars?.[node.id] : undefined);
    }
  }
  return limits;
}

export interface WatchBotDailyBarObservation {
  contextKey: string;
  counts: DailyMovingAverageBarCounts;
}

export function watchBotDailyBarContext(strategy: unknown, stocks: unknown, session: string, timeframe: string, params: unknown): string {
  return JSON.stringify([strategy, stocks, session, timeframe, params]);
}

export function watchBotDailyBarHint(count?: number): string {
  return count !== undefined ? `확보 ${count}봉 · 상한 ${count}` : "실행 시 확보 봉 수로 판정";
}
