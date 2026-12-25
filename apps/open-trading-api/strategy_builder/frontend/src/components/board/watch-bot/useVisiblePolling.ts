"use client";

import { useVisiblePolling as useSharedVisiblePolling } from "@/generated/frontend-shared/hooks/use-visible-polling";

/** 워치봇 GET 화면 공용: 최초 조회 + 15초 + focus/visibility 복귀 갱신. */
export function useVisiblePolling(
  refresh: (background: boolean) => void | Promise<void>,
  intervalMs = 15_000,
) {
  useSharedVisiblePolling(refresh, intervalMs, { pollOnFocus: true });
}
