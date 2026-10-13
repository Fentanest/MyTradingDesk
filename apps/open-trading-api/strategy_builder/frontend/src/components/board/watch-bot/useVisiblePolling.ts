"use client";

import { useEffect } from "react";

/** 워치봇 GET 화면 공용: 최초 조회 + 15초 + focus/visibility 복귀 갱신. */
export function useVisiblePolling(
  refresh: (background: boolean) => void | Promise<void>,
  intervalMs = 15_000,
) {
  useEffect(() => {
    void refresh(false);
    const poll = () => {
      if (document.visibilityState === "visible") void refresh(true);
    };
    const timer = window.setInterval(poll, intervalMs);
    window.addEventListener("focus", poll);
    document.addEventListener("visibilitychange", poll);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", poll);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [intervalMs, refresh]);
}
