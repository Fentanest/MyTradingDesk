import type { BuilderGraphTrigger, BuilderState } from "@/types/builder";
import type { StrategyInfo } from "@/types/signal";
import {
  GRAPH_TRIGGER_DEFINITIONS,
  isBuilderGraphTrigger,
  type GraphTriggerDefinition,
} from "@/lib/builder/runtimeSupport";

type WatchBotStrategyMetadataRef = {
  id?: string | null;
  strategy_id?: string | null;
  strategy_name?: string | null;
  strategy_kind?: string | null;
  strategy_description?: string | null;
  strategy_tags?: string[] | null;
  builder_state?: BuilderState | Record<string, unknown> | null;
};

type BuilderMetadataSnapshot = {
  id?: string;
  name?: string;
  description?: string;
  category?: string;
  tags: string[];
};

export type WatchBotStrategyResolution = "id" | "name" | "fallback";

export type ResolvedWatchBotStrategy = {
  strategy: StrategyInfo;
  resolution: WatchBotStrategyResolution;
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function sanitizeText(value: unknown) {
  if (typeof value !== "string") {
    return "";
  }
  return value.trim();
}

function sanitizeTags(value: unknown) {
  if (!Array.isArray(value)) {
    return [];
  }
  return value
    .map((item) => (typeof item === "string" ? item.trim() : ""))
    .filter((item) => item.length > 0);
}

function humanizeStrategyParamKey(key: string) {
  return key
    .replace(/_/g, " ")
    .replace(/([a-z])([A-Z])/g, "$1 $2")
    .trim();
}

function readBuilderMetadata(
  builderState?: BuilderState | Record<string, unknown> | null,
): BuilderMetadataSnapshot {
  if (!isRecord(builderState) || !isRecord(builderState.metadata)) {
    return { tags: [] };
  }
  const metadata = builderState.metadata;
  return {
    id: sanitizeText(metadata.id) || undefined,
    name: sanitizeText(metadata.name) || undefined,
    description: sanitizeText(metadata.description) || undefined,
    category: sanitizeText(metadata.category) || undefined,
    tags: sanitizeTags(metadata.tags),
  };
}

export function normalizeStrategyName(value?: string | null) {
  return (value || "").replace(/^📁\s*/, "").trim();
}

export function strategyDisplayName(strategy: StrategyInfo | null) {
  if (!strategy) {
    return "";
  }
  return normalizeStrategyName(strategy.name);
}

/** 생성·수정 화면이 전략의 모든 entrypoint를 읽는 단일 경계입니다. */
export function watchBotStrategyTriggers(
  strategy: StrategyInfo | null,
): readonly GraphTriggerDefinition[] {
  if (!strategy) {
    return [];
  }
  const builderGraph = strategy.builder_state?.algorithm?.graph;
  const fromBuilder = Array.isArray(builderGraph?.entrypoints)
    ? builderGraph.entrypoints
        .map((entrypoint) => entrypoint?.trigger)
        .filter(isBuilderGraphTrigger)
    : [];
  const fromSummary = Array.isArray(strategy.graph_summary?.entry_triggers)
    ? strategy.graph_summary.entry_triggers.filter(isBuilderGraphTrigger)
    : [];
  const legacy = isBuilderGraphTrigger(strategy.graph_summary?.entry_trigger)
    ? [strategy.graph_summary.entry_trigger]
    : [];
  const selected = new Set<BuilderGraphTrigger>(
    fromBuilder.length > 0
      ? fromBuilder
      : fromSummary.length > 0
        ? fromSummary
        : legacy.length > 0
          ? legacy
          : ["bar_close"],
  );
  return GRAPH_TRIGGER_DEFINITIONS.filter((definition) =>
    selected.has(definition.value),
  );
}

export function strategyKindLabel(kind?: string | null) {
  if (kind === "workspace") {
    return "내 전략";
  }
  if (kind === "template") {
    return "프리셋 전략";
  }
  if (kind === "strategy") {
    return "기본 전략";
  }
  return kind || "기본 전략";
}

export function strategyKindFromSource(strategy: StrategyInfo | null) {
  if (!strategy) {
    return null;
  }
  if (strategy.source === "local" || strategy.isLocal) {
    return "workspace";
  }
  if (strategy.source === "template") {
    return "template";
  }
  return "strategy";
}

export function effectiveStrategyKind(kind: string | null | undefined, strategy: StrategyInfo | null) {
  return kind || strategyKindFromSource(strategy) || "strategy";
}

export function buildWatchBotStrategySelection(strategy: StrategyInfo) {
  const strategy_kind = strategyKindFromSource(strategy) || "strategy";
  return {
    strategy_id: strategy.id,
    strategy_name: strategyDisplayName(strategy),
    strategy_kind,
    builder_state:
      strategy.source === "local" || strategy.isLocal
        ? strategy.builder_state
        : undefined,
  };
}

function inferFallbackKind(ref: WatchBotStrategyMetadataRef) {
  if (ref.strategy_kind) {
    return ref.strategy_kind;
  }
  if (
    (ref.strategy_id || "").startsWith("local_") ||
    ref.builder_state ||
    sanitizeText(ref.strategy_description) ||
    sanitizeTags(ref.strategy_tags).length > 0
  ) {
    return "workspace";
  }
  return "strategy";
}

export function makeFallbackWatchBotStrategy(ref: WatchBotStrategyMetadataRef): StrategyInfo {
  const metadata = readBuilderMetadata(ref.builder_state);
  const inferredKind = inferFallbackKind(ref);
  const normalizedName =
    normalizeStrategyName(ref.strategy_name) ||
    normalizeStrategyName(metadata.name) ||
    "이전 저장 전략";
  const description =
    sanitizeText(ref.strategy_description) || metadata.description || "";
  const tags = sanitizeTags(ref.strategy_tags).length > 0 ? sanitizeTags(ref.strategy_tags) : metadata.tags;
  return {
    id:
      sanitizeText(ref.strategy_id) ||
      (metadata.id ? `watchbot-${metadata.id}` : `watchbot-${ref.id || "legacy"}`),
    name: normalizedName,
    description,
    category: metadata.category || inferredKind || "watchbot",
    tags,
    params: [],
    builder_state: ref.builder_state as StrategyInfo["builder_state"],
    isLocal: inferredKind === "workspace",
    source:
      inferredKind === "workspace"
        ? "local"
        : inferredKind === "template"
          ? "template"
          : "backend",
  };
}

export function resolveWatchBotStrategyInfo(
  strategies: StrategyInfo[],
  ref: WatchBotStrategyMetadataRef,
): ResolvedWatchBotStrategy {
  const normalizedId = sanitizeText(ref.strategy_id);
  if (normalizedId) {
    const matchedById = strategies.find((strategy) => strategy.id === normalizedId);
    if (matchedById) {
      return {
        strategy: matchedById,
        resolution: "id",
      };
    }
  }
  const metadata = readBuilderMetadata(ref.builder_state);
  const nameCandidates = [
    normalizeStrategyName(ref.strategy_name),
    normalizeStrategyName(metadata.name),
  ].filter((value, index, array) => value && array.indexOf(value) === index);
  for (const candidate of nameCandidates) {
    const matchedByName = strategies.find(
      (strategy) => strategyDisplayName(strategy) === candidate,
    );
    if (matchedByName) {
      return {
        strategy: matchedByName,
        resolution: "name",
      };
    }
  }
  return {
    strategy: makeFallbackWatchBotStrategy(ref),
    resolution: "fallback",
  };
}

export function resolveWatchBotStrategy(
  strategies: StrategyInfo[],
  ref: WatchBotStrategyMetadataRef,
) {
  return resolveWatchBotStrategyInfo(strategies, ref).strategy;
}

export function watchBotStrategyResolutionLabel(resolution: WatchBotStrategyResolution) {
  if (resolution === "name") {
    return "이름 기준 복원";
  }
  if (resolution === "fallback") {
    return "저장 메타 복원";
  }
  return "카탈로그 연결";
}

export function watchBotStrategyResolutionHint(resolution: WatchBotStrategyResolution) {
  if (resolution === "name") {
    return "이 작업은 전략 이름으로 복원되었습니다. 한 번 저장하면 현재 카탈로그 기준으로 다시 연결됩니다.";
  }
  if (resolution === "fallback") {
    return "이 작업은 저장된 전략 메타로 복원되었습니다. 최신 카탈로그 기준으로 정리하려면 전략을 다시 선택한 뒤 저장해야 합니다.";
  }
  return null;
}

export function watchBotStrategyResolutionShortHint(resolution: WatchBotStrategyResolution) {
  if (resolution === "name") {
    return "저장하면 현재 카탈로그 기준으로 다시 연결됩니다.";
  }
  if (resolution === "fallback") {
    return "전략을 다시 선택한 뒤 저장하면 최신 카탈로그 기준으로 정리됩니다.";
  }
  return null;
}

function inferStrategyParamUnit(name: string, label?: string) {
  const target = `${name} ${label || ""}`.toLowerCase();
  if (
    target.includes("%") ||
    target.includes("percent") ||
    target.includes("pct") ||
    target.includes("퍼센트") ||
    target.includes("비율")
  ) {
    return "%";
  }
  if (
    target.includes("ratio") ||
    target.includes("multiplier") ||
    target.includes("multiple") ||
    target.includes("배수")
  ) {
    return "배";
  }
  if (
    target.includes("lookback") ||
    target.includes("window") ||
    target.includes("period") ||
    target.includes("length") ||
    target.includes("bars") ||
    target.includes("봉") ||
    target.includes("기간")
  ) {
    return "봉";
  }
  if (
    target.includes("seconds") ||
    target.includes("interval") ||
    target.includes("cooldown") ||
    target.includes("sec") ||
    target.includes("초")
  ) {
    return "초";
  }
  if (
    target.includes("quantity") ||
    target.includes("qty") ||
    target.includes("shares") ||
    target.includes("수량")
  ) {
    return "주";
  }
  return "";
}

function formatStrategyParamValue(value: unknown, unit = "") {
  if (typeof value === "number" && Number.isFinite(value)) {
    if (Number.isInteger(value)) {
      return `${value.toLocaleString("ko-KR")}${unit}`;
    }
    return `${value.toLocaleString("ko-KR", {
      minimumFractionDigits: 0,
      maximumFractionDigits: 4,
    })}${unit}`;
  }
  if (typeof value === "string") {
    return value.trim();
  }
  return "";
}

export function summarizeWatchBotStrategyParams(
  strategy: StrategyInfo | null,
  params?: Record<string, unknown> | null,
  maxItems?: number,
) {
  if (!params) {
    return [];
  }

  const definedParams = strategy?.params ?? [];
  const items: Array<{ label: string; value: string }> = [];
  const seen = new Set<string>();

  for (const param of definedParams) {
    const rawValue = params[param.name];
    const value = formatStrategyParamValue(
      rawValue,
      inferStrategyParamUnit(param.name, param.label),
    );
    if (!value) {
      continue;
    }
    seen.add(param.name);
    items.push({
      label: param.label || param.name,
      value,
    });
  }

  for (const [key, rawValue] of Object.entries(params)) {
    if (seen.has(key)) {
      continue;
    }
    const value = formatStrategyParamValue(rawValue, inferStrategyParamUnit(key));
    if (!value) {
      continue;
    }
    items.push({
      label: humanizeStrategyParamKey(key),
      value,
    });
  }

  return typeof maxItems === "number" ? items.slice(0, maxItems) : items;
}
