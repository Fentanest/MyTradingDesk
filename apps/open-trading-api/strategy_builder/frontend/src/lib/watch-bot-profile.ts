export type WatchBotWorkspaceKind = "dry-run" | "live-order";

export const WATCH_BOT_WORKSPACE_KIND: WatchBotWorkspaceKind =
  process.env.NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND === "live-order"
    ? "live-order"
    : "dry-run";

export const WATCH_BOT_API_PREFIX =
  process.env.NEXT_PUBLIC_WATCH_BOT_API_PREFIX?.trim() ||
  (WATCH_BOT_WORKSPACE_KIND === "live-order"
    ? "/api/auto-trading/live-order"
    : "/api/auto-trading/dry-run");

export const WATCH_BOT_WORKSPACE_LABEL =
  WATCH_BOT_WORKSPACE_KIND === "live-order" ? "실주문 전용" : "dry-run 전용";

export const WATCH_BOT_WORKSPACE_BADGE =
  WATCH_BOT_WORKSPACE_KIND === "live-order"
    ? "실주문 런타임"
    : "dry-run 런타임";

export const WATCH_BOT_WORKSPACE_DESCRIPTION =
  WATCH_BOT_WORKSPACE_KIND === "live-order"
    ? "전략 감시 · 자동 주문 · 실주문 워커"
    : "전략 감시 · dry-run 시뮬레이션 워커";

export function isLiveOrderWorkspace(kind: WatchBotWorkspaceKind = WATCH_BOT_WORKSPACE_KIND) {
  return kind === "live-order";
}

