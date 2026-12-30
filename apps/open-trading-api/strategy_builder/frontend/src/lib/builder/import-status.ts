import type { BuilderState } from "@/types/builder";
import {
  graphHasLiveOnlyTrigger,
  graphTriggerDefinitions,
  normalizeGraphEntrypoints,
} from "./runtimeSupport";
import { buildYamlString } from "./yamlSerializer";
import { parseYamlToBuilderState } from "./yamlImporter";

export type ImportedStrategyBadge = {
  label: string;
  title: string;
  tone: "solid" | "muted" | "down";
};

/** YAML preview text derived from the stored strategy definition only. */
export function strategyYamlPreview(state: BuilderState): string {
  return buildYamlString(state);
}

/**
 * Badges shown on an imported strategy card. Capability comes from the stored
 * graph via runtimeSupport; validation only claims what a local round-trip
 * through the canonical serializer/importer actually confirms.
 */
export function importedStrategyBadges(state: BuilderState): ImportedStrategyBadge[] {
  if (!state || typeof state !== "object") {
    return [
      {
        label: "검증 필요",
        title: "손상된 전략 데이터 형식입니다. 조건이나 설정값을 읽을 수 없습니다.",
        tone: "down",
      },
    ];
  }
  let entrypoints: ReturnType<typeof normalizeGraphEntrypoints> = [];
  try {
    if (state.algorithm?.graph) {
      entrypoints = normalizeGraphEntrypoints(state.algorithm.graph);
    }
  } catch {
    entrypoints = [];
  }
  const triggers = graphTriggerDefinitions(entrypoints).map((definition) => definition.label);
  const liveOnly = graphHasLiveOnlyTrigger(entrypoints);
  const indicatorCount = Array.isArray(state.indicators) ? state.indicators.length : 0;
  const timeframe = typeof state.signalTimeframe === "string" && state.signalTimeframe.trim() ? state.signalTimeframe.trim() : "1d";
  let validated = false;
  try {
    validated = parseYamlToBuilderState(strategyYamlPreview(state)).validationErrors.length === 0;
  } catch {
    validated = false;
  }
  return [
    {
      label: validated ? "검증됨" : "검증 필요",
      title: validated
        ? "저장된 전략을 YAML로 직렬화해 다시 읽는 검사를 통과했습니다."
        : "저장된 전략을 YAML로 다시 읽는 과정에서 검증 오류가 발견되었습니다.",
      tone: validated ? "solid" : "down",
    },
    { label: `지표 ${indicatorCount}개`, title: `지표 ${indicatorCount}개`, tone: "muted" },
    { label: `타임프레임 ${timeframe}`, title: `신호 타임프레임 ${timeframe}`, tone: "muted" },
    liveOnly
      ? {
          label: "실전 전용 트리거 포함",
          title: `평가 시점: ${triggers.join(", ") || "확인 필요"} · 모의 실행이 차단됩니다.`,
          tone: "muted",
        }
      : {
          label: "모의 실행 가능",
          title: `평가 시점: ${triggers.join(", ") || "봉 마감"} · 실전 전용 트리거가 없습니다.`,
          tone: "muted",
        },
  ];
}
