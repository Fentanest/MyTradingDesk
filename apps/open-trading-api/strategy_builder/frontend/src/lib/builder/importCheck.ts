import { parseYamlToBuilderState } from "@/lib/builder/yamlImporter";
import { validateStrategyImport, type StrategyImportValidationResponse } from "@/lib/api/strategies";
import type { BuilderState } from "@/types/builder";

export type ImportValidator = (
  payload: { yaml: string; builder_state: BuilderState },
  signal?: AbortSignal,
) => Promise<StrategyImportValidationResponse>;

/**
 * 가져오기 검사: 로컬 변환 → 서버(Rust 정본) 검증. 서버가 통과시키지 않으면 던진다(fail-closed).
 * 로컬 오류는 서버를 부르지 않는다. 경고는 로컬·서버를 합쳐 중복을 뺀다.
 */
export async function checkStrategyImport(
  source: string,
  signal?: AbortSignal,
  validate: ImportValidator = validateStrategyImport,
): Promise<{ state: BuilderState; warnings: string[] }> {
  const local = parseYamlToBuilderState(source);
  if (local.validationErrors.length) throw new Error(local.validationErrors.join("\n"));
  const response = await validate({ yaml: source, builder_state: local.state }, signal);
  const report = response?.report;
  if (!report || response.status !== "success") {
    throw new Error(response?.message || "서버 검사 결과를 확인하지 못했습니다.");
  }
  if (!report.valid) throw new Error((report.errors ?? []).join("\n") || "서버 검사를 통과하지 못했습니다.");
  const warnings = [...new Set([...local.warnings, ...(report.warnings ?? [])])];
  return { state: local.state, warnings };
}
