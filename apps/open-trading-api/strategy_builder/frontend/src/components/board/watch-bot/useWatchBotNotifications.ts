"use client";

import { useEffect, useRef } from "react";
import { useToast } from "@/components/ui/Toast";
import {
  alertText,
  alertTone,
  initialAlertCursor,
  pickFreshAlerts,
  type AlertCursor,
} from "@/lib/watch-bot/notifications";
import type { WatchBotEvent } from "@/types/watch-bot";

/** 서버 알림 이벤트 → 토스트 + 브라우저 알림의 단일 경로. 같은 이벤트는 한 번만 보낸다. */
export function useWatchBotNotifications(events: readonly WatchBotEvent[] | undefined) {
  const toast = useToast();
  const cursorRef = useRef<AlertCursor>(initialAlertCursor());

  useEffect(() => {
    const { fresh, cursor } = pickFreshAlerts(events, cursorRef.current);
    cursorRef.current = cursor;
    for (const event of fresh) {
      const { title, body } = alertText(event);
      toast.addToast(alertTone(event.alert_kind!), `${title} · ${body}`, 8000);
      if (
        typeof window !== "undefined" &&
        window.isSecureContext !== false &&
        "Notification" in window &&
        Notification.permission === "granted"
      ) {
        try {
          new Notification(title, { body, tag: `watch-bot-${event.seq}` });
        } catch {
          // 알림 생성을 막는 브라우저에서는 토스트가 대체한다.
        }
      }
    }
  }, [events, toast]);
}
