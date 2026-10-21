/**
 * 빌더 작업공간의 표시·기본 전략 적재 규칙(SW-P16 D37·D48).
 *
 * - 분류는 화면에 한국어 이름으로만 낸다. 저장 값(YAML category)은 그대로 둔다.
 * - 기본 전략 적재는 목록 실패·일부 상세 실패를 「전략 0개」와 구분해 돌려준다.
 */

import type { StrategyTemplateDetailResponse, StrategyTemplatesResponse } from "@/lib/api/strategies";
import type { BuilderIndicator, BuilderRuntimeParam, BuilderState } from "@/types/builder";
import type { ParamValue } from "@/types/file";

export const STRATEGY_CATEGORY_OPTIONS: readonly { value: string; label: string }[] = [
  { value: "trend", label: "추세" },
  { value: "momentum", label: "모멘텀" },
  { value: "mean_reversion", label: "평균회귀" },
  { value: "volatility", label: "변동성" },
  { value: "volume", label: "거래량" },
  { value: "intraday", label: "장중" },
  { value: "composite", label: "복합" },
  { value: "custom", label: "커스텀" },
];

export function strategyCategoryLabel(category: string | null | undefined): string {
  return STRATEGY_CATEGORY_OPTIONS.find((option) => option.value === category)?.label ?? "기타";
}

export interface BackendPresetStrategy {
  id: string;
  name: string;
  description: string;
  category: string;
  tags: string[];
  state: BuilderState;
}

export interface PresetLoadResult {
  presets: BackendPresetStrategy[];
  /** 목록 자체를 받지 못함 — 0개와 다르다. */
  listFailed: boolean;
  /** 목록에 있었지만 상세·해석에 실패한 수. */
  failed: number;
  total: number;
}

export async function loadPresetTemplates(
  list: () => Promise<StrategyTemplatesResponse>,
  detail: (id: string) => Promise<StrategyTemplateDetailResponse>,
  parse: (yaml: string) => { state: BuilderState },
): Promise<PresetLoadResult> {
  let templates: StrategyTemplatesResponse["templates"];
  try {
    const response = await list();
    templates = response.templates || response.data || [];
  } catch {
    return { presets: [], listFailed: true, failed: 0, total: 0 };
  }
  const loaded = await Promise.allSettled(
    templates.map(async (template) => ({
      id: template.id,
      name: template.name,
      description: template.description,
      category: template.category,
      tags: template.tags || [],
      state: parse((await detail(template.id)).data.yaml).state,
    } satisfies BackendPresetStrategy)),
  );
  const presets = loaded.flatMap((item) => (item.status === "fulfilled" ? [item.value] : []));
  return { presets, listFailed: false, failed: templates.length - presets.length, total: templates.length };
}

/** 기본 전략 적재 상태 문구 — 실패가 없으면 null. */
export function presetLoadIssueText(result: Pick<PresetLoadResult, "listFailed" | "failed" | "total">): string | null {
  if (result.listFailed) return "기본 전략 목록을 불러오지 못했습니다.";
  if (result.failed > 0) return `기본 전략 ${result.total}개 중 ${result.failed}개를 불러오지 못했습니다.`;
  return null;
}

/**
 * BD-06: 지표 매개변수가 전략 매개변수 참조(`$period`)면 화면에는 그 기본값을 보인다.
 * 표시 전용 사본이다 — 저장 문서의 참조는 그대로 둔다.
 */
export function resolveParamForDisplay(
  value: ParamValue,
  runtimeParams: readonly Pick<BuilderRuntimeParam, "id" | "name" | "defaultValue">[],
): ParamValue {
  if (typeof value !== "string") return value;
  const name = /^\$(?:params\.)?([A-Za-z_][A-Za-z0-9_]*)$/.exec(value)?.[1];
  if (!name) return value;
  const param = runtimeParams.find((candidate) => candidate.id === name || candidate.name === name);
  return param?.defaultValue ?? value;
}

export function indicatorsForDisplay(
  indicators: readonly BuilderIndicator[],
  runtimeParams: readonly Pick<BuilderRuntimeParam, "id" | "name" | "defaultValue">[],
): BuilderIndicator[] {
  return indicators.map((indicator) => ({
    ...indicator,
    // F7: 지표 종류 참조(`$kospi_ma_type`)도 표시용으로 푼다 — 못 풀면 원 참조 그대로(이름은 별칭으로 보인다).
    indicatorId: String(resolveParamForDisplay(indicator.indicatorId, runtimeParams)),
    params: Object.fromEntries(
      Object.entries(indicator.params).map(([key, value]) => [key, resolveParamForDisplay(value, runtimeParams)]),
    ),
  }));
}

/**
 * SW-P16-F6: 입력 칸에 보일 값 — 참조(`$이름`)면 그 전략 매개변수의 기본값, 없으면 fallback(지표 자체 기본값).
 * 숫자 칸은 숫자만 받으므로 숫자로 바꿀 수 없는 값도 fallback 으로 둔다. 저장 값은 바꾸지 않는다.
 */
export function paramInputNumber(
  raw: ParamValue | undefined,
  fallback: number | undefined,
  runtimeParams: readonly Pick<BuilderRuntimeParam, "id" | "name" | "defaultValue">[],
): number | undefined {
  const resolved = raw === undefined ? undefined : resolveParamForDisplay(raw, runtimeParams);
  if (typeof resolved === "number" && Number.isFinite(resolved)) return resolved;
  if (typeof resolved === "string" && resolved.trim() !== "" && Number.isFinite(Number(resolved))) return Number(resolved);
  return fallback;
}

/**
 * SW-P16-F7: 선택 칸·지표 종류처럼 문자열 자리에 들어간 참조의 표시값. 풀리면 기본값,
 * 못 풀면 원 참조를 unresolved 로 돌려 화면이 「참조: $이름(해석 불가)」로 사실대로 보이게 한다
 * (숨기거나 첫 선택지·기본값으로 바꿔 보이지 않는다). 저장 값은 바꾸지 않는다.
 */
export function refDisplay(
  value: ParamValue | undefined,
  runtimeParams: readonly Pick<BuilderRuntimeParam, "id" | "name" | "defaultValue">[],
): { value: string; unresolved: string | null } {
  const shown = value === undefined ? "" : String(resolveParamForDisplay(value, runtimeParams) ?? "");
  return { value: shown, unresolved: /^\$/.test(shown) ? shown : null };
}

export function unresolvedRefLabel(ref: string): string {
  return `참조: ${ref}(해석 불가)`;
}

function isRef(value: unknown): boolean {
  return typeof value === "string" && /^\$(?:params\.)?[A-Za-z_][A-Za-z0-9_]*$/.test(value);
}

/**
 * SW-P16-F8: 선택 칸에서 참조가 목록 밖 값이면(못 풀었거나, 풀었지만 선택지에 없음) 그 사실을 보이는 선택지 문구.
 * 참조가 아니거나 목록 안 값이면 null — 선택 칸이 첫 선택지로 바뀌어 보이는 일을 막는다.
 */
export function refOptionLabel(
  raw: ParamValue | undefined,
  runtimeParams: readonly Pick<BuilderRuntimeParam, "id" | "name" | "defaultValue">[],
  known: readonly string[],
): string | null {
  if (!isRef(raw)) return null;
  const shown = refDisplay(raw, runtimeParams);
  if (shown.unresolved) return unresolvedRefLabel(shown.unresolved);
  return known.includes(shown.value) ? null : `참조: ${String(raw)} = ${shown.value}(목록에 없음)`;
}

/**
 * SW-P16-F8: 숫자 칸 표시 — 참조가 숫자로 풀리면 그 값, 못 풀거나 숫자가 아니면 빈칸과 사실 문구(placeholder).
 * 참조를 fallback(0·지표 기본값)으로 덮지 않는다. 참조가 아닌 값은 기존대로(숫자 아니면 fallback).
 */
export function numericInputDisplay(
  raw: ParamValue | undefined,
  fallback: number | undefined,
  runtimeParams: readonly Pick<BuilderRuntimeParam, "id" | "name" | "defaultValue">[],
): { value: number | ""; placeholder?: string } {
  if (isRef(raw)) {
    const shown = refDisplay(raw, runtimeParams);
    if (shown.unresolved) return { value: "", placeholder: unresolvedRefLabel(shown.unresolved) };
    const parsed = paramInputNumber(raw, undefined, runtimeParams);
    return parsed === undefined ? { value: "", placeholder: `참조: ${String(raw)} = ${shown.value}(숫자 아님)` } : { value: parsed };
  }
  return { value: paramInputNumber(raw, fallback, runtimeParams) ?? "" };
}

const PRICE_OPERAND_FIELDS = new Set(["close", "open", "high", "low", "price", "volume"]);

/**
 * SW-P16-F8: 조건 피연산자 표시 — 비교 대상이 참조(`compare_to: $rhs`, `indicator: $lhs`)면 가져오기는 값/별칭으로
 * 담아 둔다. 표시할 때는 그 기본값이 가리키는 실제 종류로 보인다: 지표 별칭이면 지표, 가격 필드면 가격,
 * 숫자면 숫자, 그 밖의 문자·불리언은 그 값. 못 풀면 unresolvedRef 로 알린다. 저장 피연산자는 바꾸지 않는다.
 */
export function operandForDisplay<T extends { type: string; value?: unknown; indicatorAlias?: string; indicatorOutput?: string }>(
  operand: T,
  indicatorAliases: readonly { alias: string; output?: string }[],
  runtimeParams: readonly Pick<BuilderRuntimeParam, "id" | "name" | "defaultValue">[],
): { operand: T | { type: "value"; value: ParamValue } | { type: "price"; priceField: string } | { type: "indicator"; indicatorAlias: string; indicatorOutput: string }; unresolvedRef: string | null } {
  const raw = operand.type === "value" ? operand.value : operand.type === "indicator" ? operand.indicatorAlias : undefined;
  if (!isRef(raw)) return { operand, unresolvedRef: null };
  const resolved = resolveParamForDisplay(raw as string, runtimeParams);
  if (isRef(resolved)) return { operand, unresolvedRef: String(resolved) };
  if (typeof resolved === "string") {
    const indicator = indicatorAliases.find((row) => row.alias === resolved);
    if (indicator) return { operand: { type: "indicator", indicatorAlias: resolved, indicatorOutput: operand.indicatorOutput ?? indicator.output ?? "value" }, unresolvedRef: null };
    if (PRICE_OPERAND_FIELDS.has(resolved)) return { operand: { type: "price", priceField: resolved }, unresolvedRef: null };
    if (resolved.trim() !== "" && Number.isFinite(Number(resolved))) return { operand: { type: "value", value: Number(resolved) }, unresolvedRef: null };
  }
  return { operand: { type: "value", value: resolved }, unresolvedRef: null };
}
