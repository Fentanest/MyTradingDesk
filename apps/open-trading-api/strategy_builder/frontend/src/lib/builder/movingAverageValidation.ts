import { resolveParamRef } from "./resolveParamRef";
import type { ParamValue } from "@/types/file";
import type { BuilderIndicator, BuilderState } from "@/types/builder";
import {
  DAILY_MOVING_AVERAGE_MAX_PERIOD,
  DAILY_MOVING_AVERAGE_LIMIT_REASON,
  getIndicatorById,
} from "./constants";

type SeriesContext = Pick<BuilderState, "entry" | "trading" | "exit"> & {
  algorithm?: Pick<BuilderState["algorithm"], "graph">;
};
type ValidationSource = "builder_state" | "server_yaml";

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

export function movingAveragePeriodMax(
  indicator: BuilderIndicator,
  state: SeriesContext,
  baseTimeframe = "1d",
  source: ValidationSource = "builder_state",
): number | undefined {
  const def = getIndicatorById(indicator.indicatorId);
  const max = def?.params.find((param) => param.name === "period")?.max;
  if (def?.category !== "moving_average") return max;
  // Even stage-mode builder_state executes its graph. Server legacy
  // YAML transfers condition metadata onto indicators in the Rust planner.
  if (state.algorithm && source === "builder_state") {
    const nodes = state.algorithm.graph.nodes.filter((node) =>
      node.kind === "indicator" && node.data?.alias === indicator.alias);
    return (nodes.length ? nodes.some((node) => isDaily(node.data?.series_timeframe, baseTimeframe))
      : isDaily("context", baseTimeframe)) ? DAILY_MOVING_AVERAGE_MAX_PERIOD : max;
  }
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
  return isDaily(timeframe, baseTimeframe) ? DAILY_MOVING_AVERAGE_MAX_PERIOD : max;
}

export function movingAverageValidationErrors(state: BuilderState, baseTimeframe = state.signalTimeframe ?? "1d", runtimeParams: Record<string, number | string> = {}, source: ValidationSource = "builder_state"): string[] {
  const errors: string[] = [];
  const defaults = { ...Object.fromEntries(state.algorithm.runtimeParams.map((param) => [param.name, param.defaultValue])), ...runtimeParams };
  const params = state.algorithm.runtimeParams.map(p => ({ ...p, defaultValue: defaults[p.name] }));
  // For server stage/legacy YAML, Rust derives the indicator's
  // timeframe from its conditions. Imported builder_state sends the UI graph.
  if (source === "server_yaml" && state.algorithm.builderMode === "stage_builder") {
    for (const declared of state.indicators) {
      // P6 keeps references in the editable document; resolve only for validation.
      const id = resolveParamRef("strategy.indicators[].id", declared.indicatorId, params);
      if (id.status !== "resolved") continue;
      const indicator = { ...declared, indicatorId: String(id.value) };
      if (getIndicatorById(indicator.indicatorId)?.category !== "moving_average") continue;
      if (movingAveragePeriodMax(indicator, state, baseTimeframe, source) !== DAILY_MOVING_AVERAGE_MAX_PERIOD) continue;
      const raw = indicator.params.period;
      const resolved = resolveParamRef("strategy.indicators[].params.period", raw, params);
      const period = resolved.status === "resolved" && typeof resolved.value === "number" ? resolved.value : undefined;
      if (period !== undefined && period > DAILY_MOVING_AVERAGE_MAX_PERIOD) {
        errors.push(`${indicator.displayName || indicator.alias}: period ${period} > ${DAILY_MOVING_AVERAGE_MAX_PERIOD}. ${DAILY_MOVING_AVERAGE_LIMIT_REASON}`);
      }
    }
  } else {
    // All builder_state modes execute the indicator graph.
    for (const node of state.algorithm.graph.nodes) {
      const data = node.data;
      const id = resolveParamRef("strategy.graph.nodes[].data.indicator_id", data?.indicator_id as ParamValue | undefined, params);
      const indicatorId = id.status === "resolved" ? id.value : undefined;
      if (node.kind !== "indicator" || !data || typeof indicatorId !== "string" ||
          getIndicatorById(indicatorId)?.category !== "moving_average" ||
          !isDaily(data.series_timeframe, baseTimeframe)) continue;
      const raw = (data.params as Record<string, unknown> | undefined)?.period;
      const resolved = resolveParamRef("strategy.graph.nodes[].data.params.period", raw as ParamValue | undefined, params);
      const period = resolved.status === "resolved" && typeof resolved.value === "number" ? resolved.value : undefined;
      if (period !== undefined && period > DAILY_MOVING_AVERAGE_MAX_PERIOD) {
        errors.push(`${node.title || node.id}: period ${period} > ${DAILY_MOVING_AVERAGE_MAX_PERIOD}. ${DAILY_MOVING_AVERAGE_LIMIT_REASON}`);
      }
    }
  }
  return errors;
}
