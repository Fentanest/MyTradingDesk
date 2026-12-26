import type {
  TradingAgentsAlphaQuotaResponse,
  TradingAgentsModelOption,
  TradingAgentsProviderMeta,
  TradingAgentsRun,
  TradingAgentsRunMessage,
  TradingAgentsRunRequest,
  TradingAgentsRunSummary,
} from "@/lib/api/trading-agents";
import { formatKstTimestamp, formatNumber } from "@/generated/frontend-shared/utils/desk-format";

/**
 * Alpha Vantage 데이터 조회 횟수이며 분석 실행 횟수와 같지 않다.
 * `settled` — 이번 조회 회차가 끝났는데(성공·실패) 잔여 값이 없으면 「조회 실패」.
 */
export function alphaQuotaNotice(quota: TradingAgentsAlphaQuotaResponse | null, settled = false): string {
  if (!quota) return settled ? "분석 데이터 조회 잔여 조회 실패" : "분석 데이터 조회 잔여 확인 중";
  if (quota.rate_limit_detected_at) return "분석 데이터 조회 한도 도달";
  return `분석 데이터 조회 잔여 약 ${formatNumber(quota.estimated_remaining)}/25회`;
}

/*
 * 상태 색 — 완료·정상은 성공 색(초록 점), 실패는 위험 색(빨강 점), 진행 중은 강조,
 * 나머지는 중립이다. 상승·하락 색(국장 빨강·파랑)은 가격 방향 전용이라 상태에 쓰지 않는다.
 */
export type StatusTone = "ok" | "fail" | "warn" | "active" | "idle";

export function toneBadge(tone: StatusTone): { className: string; dot: string | null; color?: string } {
  switch (tone) {
    case "ok":
      return { className: "ds-badge ds-badge--muted", dot: "ds-dot ds-dot--live", color: "var(--ds-success)" };
    case "fail":
      return { className: "ds-badge ds-badge--muted", dot: "ds-dot ds-dot--danger", color: "var(--ds-danger)" };
    case "warn":
      return { className: "ds-badge ds-badge--muted", dot: "ds-dot ds-dot--warn", color: "var(--ds-warning)" };
    case "active":
      return { className: "ds-badge ds-badge--solid", dot: null };
    default:
      return { className: "ds-badge ds-badge--muted", dot: null };
  }
}

export const RUN_STATUS_META: Record<string, { label: string; tone: StatusTone }> = {
  queued: { label: "대기", tone: "idle" },
  running: { label: "실행 중", tone: "active" },
  completed: { label: "완료", tone: "ok" },
  failed: { label: "실패", tone: "fail" },
  cancelled: { label: "취소", tone: "idle" },
};

export const AGENT_STATUS_META: Record<string, { label: string; tone: StatusTone }> = {
  pending: { label: "대기", tone: "idle" },
  in_progress: { label: "진행 중", tone: "active" },
  completed: { label: "완료", tone: "ok" },
};

/** 종료된 실행(cancelled/failed)에 남은 in_progress 는 활성 배지가 아니라 중단됨으로 표시한다. */
export function effectiveAgentStatus(runStatus: string, agentStatus: string): { label: string; tone: StatusTone } {
  if ((runStatus === "cancelled" || runStatus === "failed") && agentStatus === "in_progress") {
    return { label: "중단됨", tone: runStatus === "failed" ? "fail" : "idle" };
  }
  return AGENT_STATUS_META[agentStatus] ?? { label: agentStatus, tone: "idle" };
}

const SUMMARY_NULL_CLEARS_FIELDS = new Set(["queue_position", "current_report_section"]);

/** 최신 요약의 상태·큐는 유지하되, 요약의 null/undefined 가 상세의 유효 필드를 지우지 않는다. */
export function mergeSelectedRun(
  summary: TradingAgentsRunSummary | null | undefined,
  detail: TradingAgentsRun | null | undefined,
): TradingAgentsRun | null {
  if (!summary) return null;
  const base = detail && detail.run_id === summary.run_id ? detail : null;
  if (!base) return summary as TradingAgentsRun;
  const merged: Record<string, unknown> = { ...(base as unknown as Record<string, unknown>), ...(summary as unknown as Record<string, unknown>) };
  for (const [key, value] of Object.entries(summary as unknown as Record<string, unknown>)) {
    if (value == null && !SUMMARY_NULL_CLEARS_FIELDS.has(key)) {
      const previous = (base as unknown as Record<string, unknown>)[key];
      if (previous !== undefined) merged[key] = previous;
    }
  }
  return merged as unknown as TradingAgentsRun;
}

type RunRequestWithLegacyModels = TradingAgentsRunRequest & {
  quick_think_llm?: string | null;
  deep_think_llm?: string | null;
};

/** 실행 기록의 사용 모델 표기 — 옛 키(quick_think_llm/deep_think_llm)도 안전하게 읽는다. */
export function formatRunModels(
  request: RunRequestWithLegacyModels | null | undefined,
  providers: readonly TradingAgentsProviderMeta[] | null | undefined,
  detailLoaded: boolean,
): string {
  if (!detailLoaded) return "—";
  const rec = (request ?? null) as Record<string, unknown> | null;
  const text = (value: unknown) => typeof value === "string" && value.trim() !== "" ? value.trim() : null;
  const providerId = text(rec?.llm_provider);
  const provider = providerId ? (providers ?? []).find((item) => item.provider === providerId) : undefined;
  const providerText = provider ? providerLabel(provider) : providerId;
  const quick = text(rec?.quick_model) ?? text(rec?.quick_think_llm);
  const deep = text(rec?.deep_model) ?? text(rec?.deep_think_llm);
  if (!providerText && !quick && !deep) return "기록 없음";
  return `${providerText ?? "—"} · ${quick ?? "—"} / ${deep ?? "—"}`;
}

/** 자료 수집 원천별 상태. 알 수 없는 값은 실패로 숨기지 않고 「확인 필요」로 둔다. */
export function sourceStatusMeta(status: string): { label: string; tone: StatusTone } {
  if (["ok", "fresh", "complete", "completed"].includes(status)) return { label: "수집됨", tone: "ok" };
  if (status === "partial") return { label: "일부 수집", tone: "warn" };
  if (status === "empty") return { label: "자료 없음", tone: "idle" };
  if (["missing", "failed", "error", "unavailable"].includes(status)) return { label: "수집 실패", tone: "fail" };
  return { label: "확인 필요", tone: "warn" };
}

export function contextBundleText(status: string | null | undefined, sources: Record<string, string> | null | undefined): string {
  const entries = Object.values(sources ?? {});
  const collected = entries.filter((value) => sourceStatusMeta(value).tone === "ok").length;
  const counts = entries.length ? ` (${entries.length}곳 중 ${collected}곳)` : "";
  if (!status) return "—";
  if (status === "ok") return `정상 수집${counts}`;
  if (status === "partial") return `일부 수집${counts}`;
  if (status === "missing") return "수집 실패";
  return `확인 필요${counts}`;
}

/*
 * 종목 표기. TradingAgents 는 국장 종목을 `000660.KS`/`.KQ` 로 받는다(서버
 * trading_graph.py 가 접미사로 국장 경로를 고른다). 사용자는 코드만 입력하고,
 * 접미사는 종목 마스터의 시장(코스피/코스닥)으로 붙인다.
 */
const KR_TICKER_RE = /^A?(\d[0-9A-Z]{5})(?:\.(KS|KQ))?$/;

export type ParsedAgentTicker =
  | { kind: "kr"; code: string; suffix: "KS" | "KQ" | null }
  | { kind: "other"; symbol: string };

export function parseAgentTicker(input: string): ParsedAgentTicker | null {
  const value = input.trim().toUpperCase();
  if (!value) return null;
  const kr = KR_TICKER_RE.exec(value);
  if (kr) return { kind: "kr", code: kr[1], suffix: (kr[2] as "KS" | "KQ" | undefined) ?? null };
  return { kind: "other", symbol: value };
}

export function krAgentTicker(code: string, exchange: "kospi" | "kosdaq"): string {
  return `${code}.${exchange === "kosdaq" ? "KQ" : "KS"}`;
}

/** 화면용 코드 — 국장은 접미사 없는 6자리, 그 밖은 기호 그대로. */
export function agentTickerCode(ticker: string): string {
  const parsed = parseAgentTicker(ticker);
  return parsed ? (parsed.kind === "kr" ? parsed.code : parsed.symbol) : ticker;
}

/** 이름이 있으면 「이름 (코드)」, 없으면 코드만 — 다른 종목 이름으로 채우지 않는다. */
export function formatAgentTicker(ticker: string, name: string | null | undefined): string {
  const code = agentTickerCode(ticker);
  return name ? `${name} (${code})` : code;
}

/* ── 실행 옵션 표기 ─────────────────────────────────────────────────── */

const PROVIDER_LABELS: Record<string, string> = {
  qwen: "Qwen (해외)",
  "qwen-cn": "Qwen (중국)",
  glm: "GLM / Z.AI (해외)",
  "glm-cn": "GLM / BigModel (중국)",
  minimax: "MiniMax (해외)",
  "minimax-cn": "MiniMax (중국)",
  openai_compatible: "OpenAI 호환 (주소 직접 지정)",
};

export function providerLabel(provider: Pick<TradingAgentsProviderMeta, "provider" | "label">): string {
  return PROVIDER_LABELS[provider.provider] ?? provider.label;
}

/**
 * 키가 필요한 공급자는 서버 meta 의 키 설정 여부(env_status, 참·거짓만)로 판단한다.
 * 키가 필요 없는 공급자(env_var 없음)는 막지 않는다.
 */
export function providerUsable(
  provider: Pick<TradingAgentsProviderMeta, "env_var">,
  envStatus: Record<string, boolean> | null | undefined,
): boolean {
  if (!provider.env_var) return true;
  return envStatus?.[provider.env_var] === true;
}

/** 기본 공급자는 키가 설정된 첫 공급자. 하나도 없으면 null(실행 잠금 + 안내). */
export function defaultProvider<T extends Pick<TradingAgentsProviderMeta, "env_var">>(
  providers: T[],
  envStatus: Record<string, boolean> | null | undefined,
): T | null {
  return providers.find((provider) => provider.env_var && envStatus?.[provider.env_var] === true) ?? null;
}

/** 모델 이름만 보인다(서버 설명 문구는 영문이라 뺀다). */
export function modelOptionLabel(option: TradingAgentsModelOption): string {
  if (option.value === "custom") return "직접 입력";
  const [name] = option.label.split(" - ");
  return name.trim() || option.value;
}

const LANGUAGE_LABELS: Record<string, string> = {
  Korean: "한국어",
  English: "영어",
  Chinese: "중국어",
  Japanese: "일본어",
  Hindi: "힌디어",
  Spanish: "스페인어",
  Portuguese: "포르투갈어",
  French: "프랑스어",
  German: "독일어",
  Arabic: "아랍어",
  Russian: "러시아어",
  __custom__: "직접 입력",
};

export function outputLanguageLabel(value: string): string {
  return LANGUAGE_LABELS[value] ?? value;
}

const SIGNAL_LABELS: Record<string, string> = {
  buy: "매수",
  overweight: "비중 확대",
  hold: "보유",
  underweight: "비중 축소",
  sell: "매도",
};

export function signalLabel(signal: string): string {
  return SIGNAL_LABELS[signal.trim().toLowerCase()] ?? signal;
}

/* ── 시각 ───────────────────────────────────────────────────────────── */

/** 존이 있는 시각만 KST 로 보인다. 존 없는 값·빈 값은 추정하지 않고 「—」. */
export function formatRunTime(iso: string | null | undefined, missing = "—"): string {
  if (!iso) return missing;
  const text = formatKstTimestamp(iso, { date: true });
  return text === "―" ? missing : text;
}

/** 저장된 옛 실행 기록은 시각이 남아 있지 않다(서버가 파일 수정 시각으로 지어내지 않는다) — 빈 「—」 대신 사유를 쓴다. */
export const RUN_TIME_MISSING = "기록 없음";

type RunTimeFields = Pick<TradingAgentsRunSummary, "created_at" | "started_at" | "completed_at"> & {
  updated_at?: string | null;
  finished_at?: string | null;
};

/** 요청 시각 — created_at 우선, 없으면 started_at 폴백. 존 없는 값은 추정하지 않는다. */
export function formatRunRequestedTime(run: RunTimeFields, missing = RUN_TIME_MISSING): string {
  for (const candidate of [run.created_at, run.started_at]) {
    const formatted = formatRunTime(candidate, "");
    if (formatted) return formatted;
  }
  return missing;
}

/** 완료 시각 — 대기 순번 → completed_at / finished_at / updated_at → 진행 중/대기 중 → 기록 없음. */
export function formatRunCompletedTime(
  run: RunTimeFields & { status?: string; queue_position?: number | null },
  missing = RUN_TIME_MISSING,
): string {
  if (run.status === "queued" && run.queue_position != null) {
    return `대기 ${run.queue_position}번`;
  }
  for (const candidate of [run.completed_at, run.finished_at, run.updated_at]) {
    const formatted = formatRunTime(candidate, "");
    if (formatted) return formatted;
  }
  if (run.status === "running") return "진행 중";
  if (run.status === "queued") return "대기 중";
  return missing;
}

/* ── 오류·실행 기록 ─────────────────────────────────────────────────── */

/** 서버 실패 원문(영문 예외·내부 주소)은 화면에 옮기지 않는다. 원문은 서버 실행 기록에 남는다. */
export function runErrorText(error: string): string {
  if (/ContextBundle|context-service|번들/i.test(error)) return "분석 자료를 받지 못해 분석을 중단했습니다.";
  if (/cancel/i.test(error)) return "분석이 중지되었습니다.";
  return "분석 중 오류로 중단되었습니다.";
}

const MESSAGE_TYPE_LABELS: Record<string, string> = {
  Agent: "분석가",
  User: "요청",
  Control: "진행",
  System: "시스템",
};

export function messageTypeLabel(type: string | undefined): string {
  if (!type) return "기록";
  return MESSAGE_TYPE_LABELS[type] ?? type;
}

export function messageContentText(message: TradingAgentsRunMessage): string {
  const content = String(message.content ?? "");
  if (message.type === "오류" || /^실행 실패:/.test(content)) return runErrorText(content);
  return content;
}

/** 쓰기 요청 실패. 서버 원문(영문) 대신 상태별 사용자 문구. */
export function requestErrorText(error: unknown): string {
  const status = typeof error === "object" && error !== null ? (error as { statusCode?: unknown }).statusCode : undefined;
  if (status === 401 || status === 403) return "권한 확인에 실패했습니다. 다시 로그인하세요.";
  if (status === 404) return "해당 분석을 찾지 못했습니다. 목록을 새로 고친 뒤 다시 시도하세요.";
  if (status === 409) return "현재 상태에서는 처리할 수 없습니다. 목록을 새로 고친 뒤 다시 확인하세요.";
  if (status === 400 || status === 422) return "입력값을 처리하지 못했습니다. 종목·분석일·모델을 확인하세요.";
  return "분석 서버에 요청하지 못했습니다. 잠시 후 다시 시도하세요.";
}

/* ── 중복 진입·미확인 집계 ─────────────────────────────────────────── */

/**
 * 비동기 확인 단계(종목 확인 → 확인 창 → 등록)가 끝날 때까지 같은 동작의 재진입을 막는다.
 * React 상태(busy)는 다음 렌더 전까지 반영되지 않으므로 동기 깃발로 막는다.
 * 화면이 해제되면 `close()` — 그 전에 시작한 진행은 `current()` 가 거짓이 되어 확인 창·등록으로 넘어가지 않는다.
 */
export function createFlightGate() {
  let running = false;
  let generation = 0;
  return {
    async run(action: (current: () => boolean) => Promise<void>): Promise<boolean> {
      if (running) return false;
      running = true;
      const mine = generation;
      try {
        await action(() => mine === generation);
        return true;
      } finally {
        running = false;
      }
    },
    close() {
      generation += 1;
    },
  };
}

/** 성공 응답이 한 번도 없으면 집계는 0 이 아니라 미확인(「—」). */
export function statusCountText(counts: Record<string, number> | null, status: string): string {
  return counts ? String(counts[status] ?? 0) : "—";
}

/** Readable excerpt shared by every market and report section. */
export function reportSummary(markdown: string): string {
  const text = markdown
    .replace(/```[^\n]*\n([\s\S]*?)```/g, "$1")
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/^\s{0,3}(?:#{1,6}\s+|>\s*|[-*+]\s+|\d+[.)]\s+)/gm, "")
    .replace(/(?<![A-Za-z0-9_])__(.*?)__(?![A-Za-z0-9_])/g, "$1")
    .replace(/(?<![A-Za-z0-9_])_([^\n]*?)_(?![A-Za-z0-9_])/g, "$1")
    .replace(/\*\*(.*?)\*\*/g, "$1")
    .replace(/([*~`])([^\n]*?)\1/g, "$2")
    .replace(/\s+/g, " ")
    .trim();
  return text.length > 240 ? `${text.slice(0, 240)}…` : text;
}
