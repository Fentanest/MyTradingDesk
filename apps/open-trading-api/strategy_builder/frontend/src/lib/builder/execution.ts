import type { StoredStrategy } from "@/types/builder";
import type { StrategyInfo, StrategyParam } from "@/types/signal";

/** Runtime values only; document definitions remain immutable in WTS. */
export function storedStrategyForExecution(stored: StoredStrategy): StrategyInfo {
  const params: StrategyParam[] = (stored.state.algorithm?.runtimeParams || []).flatMap(param => {
    const value = param.defaultValue;
    if (typeof value !== "number" && typeof value !== "string") return [];
    return [{ name: param.name, label: param.label || param.title || param.name,
      description: param.description, type: typeof value === "number" ? "number" as const : "string" as const,
      default: value, min: param.min ?? 0, max: param.max ?? Number.MAX_SAFE_INTEGER, step: param.step ?? 1 }];
  });
  return { id: `local_${stored.id}`, name: `📁 ${stored.state.metadata.name}`,
    description: stored.state.metadata.description || "내 전략", category: stored.state.metadata.category || "custom",
    tags: stored.state.metadata.tags || [], params, builder_state: stored.state, isLocal: true, source: "local" };
}
