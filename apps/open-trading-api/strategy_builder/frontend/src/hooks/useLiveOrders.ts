"use client";

import { useEffect, useState } from "react";
import { apiGet } from "@/lib/api/client";

export const LIVE_ORDERS_DISABLED_MESSAGE = "실전 주문이 꺼져 있습니다. 설정에서 실전 주문을 켠 뒤 다시 시도해 주세요.";

/** Runtime gateway consent, common to every market and broker. */
export function useLiveOrders() {
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let active = true;
    void apiGet<{ enabled: boolean }>("/api/execution/live-orders")
      .then((value) => { if (active) setEnabled(value.enabled === true); })
      .catch(() => { if (active) setFailed(true); });
    return () => { active = false; };
  }, []);
  return {
    enabled: enabled === true,
    message: enabled === true ? null : enabled === false ? LIVE_ORDERS_DISABLED_MESSAGE
      : failed ? "실전 주문 설정을 확인할 수 없습니다. 새로고침해 주세요." : "실전 주문 설정 확인 중",
  };
}
