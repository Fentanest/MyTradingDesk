import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";
import { koreanOnlyText } from "./client";

export type SearchState = { partial?: boolean; warning?: string; stale?: boolean; master_fetched_at?: string; partial_reason?: string };
export type SearchLifecycle<T> = {
  onResult?: (result: T) => void;
  isCancelled?: () => boolean;
};

/** Describe the served list without treating an unconfirmed search as a match failure. */
export function searchResultNotice(result: {
  partial?: boolean;
  warning?: string | null;
  stale?: boolean;
  master_fetched_at?: string | null;
} | null | undefined): string | null {
  if (!result) return null;
  const { partial, warning, stale, master_fetched_at: fetchedAt } = result;
  const hasMaster = !!fetchedAt && Number.isFinite(Date.parse(fetchedAt));
  const previous = stale
    ? `이전 목록${hasMaster ? ` · 기준 ${formatKstTimestamp(fetchedAt, { date: true }).replace(/ KST$/, "")}` : ""}`
    : null;

  let notice: string | null = null;
  if (warning === "ls overseas symbol master loading") {
    notice = "일부 결과만 표시 · 종목 목록을 불러오는 중입니다";
  } else if (warning?.startsWith("거래소 미확인 ")) {
    // In this user-facing warning, words like GAP can be ticker symbols.
    notice = warning;
  } else if (warning) {
    notice = koreanOnlyText(warning) ?? (partial && stale ? "일부 결과만 표시" : "조회 실패 · 일부 결과만 표시");
  } else if (partial) {
    notice = stale ? "일부 결과만 표시" : hasMaster
      ? "일부 결과만 표시 · 입력한 티커를 확인하지 못했습니다"
      : "일부 결과만 표시 · 전체 종목 목록을 불러오지 못했습니다";
  }
  return [notice, previous].filter(Boolean).join(" · ") || null;
}

/** Show the first result immediately, retry partial once, and keep it on failure. */
export async function searchWithPartialRetry<T extends SearchState>(
  load: () => Promise<T>,
  { onResult, isCancelled = () => false }: SearchLifecycle<T> = {},
  wait: () => Promise<void> = () => new Promise(resolve => setTimeout(resolve, 1_500)),
): Promise<T> {
  const first = await load();
  if (isCancelled()) return first;
  onResult?.(first);
  // 마스터 미수집 안내는 1.5초 뒤 같은 응답이 돌아올 뿐이라 중복 재시도를 생략한다.
  if (!first.partial || first.partial_reason === "catalog_uncollected") return first;
  await wait();
  if (isCancelled()) return first;
  try {
    const second = await load();
    if (isCancelled() || second.warning) return first;
    onResult?.(second);
    return second;
  } catch {
    return first;
  }
}
