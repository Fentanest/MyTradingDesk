import type { WatchBotAlertKind, WatchBotEvent } from "@/types/watch-bot";

export interface AlertCursor {
  initialized: boolean;
  lastSeq: number;
}

export const initialAlertCursor = (): AlertCursor => ({ initialized: false, lastSeq: 0 });

export const ALERT_KIND_LABEL: Record<WatchBotAlertKind, string> = {
  order_filled: "주문 체결",
  order_rejected: "주문 거절·실패",
  protective_exit: "보호 청산",
  risk_trip: "리스크 서킷",
  buy_halt: "신규 매수 중지",
  kill_switch: "전체 주문 중지",
  system_error: "시스템 오류",
};

export type AlertTone = "success" | "error" | "warning" | "info";

export function alertTone(kind: WatchBotAlertKind): AlertTone {
  switch (kind) {
    case "order_filled":
      return "success";
    case "order_rejected":
    case "system_error":
      return "error";
    case "protective_exit":
    case "risk_trip":
    case "buy_halt":
    case "kill_switch":
      return "warning";
  }
}

export function alertText(event: WatchBotEvent): { title: string; body: string } {
  const kind = event.alert_kind;
  const title = `${event.dry_run ? "[모의] " : ""}${kind ? ALERT_KIND_LABEL[kind] : "워치봇 알림"}`;
  const subject = [event.stock_name, event.stock_code ? `(${event.stock_code})` : null]
    .filter(Boolean)
    .join("");
  const detail = [
    event.job_name ? `작업 ${event.job_name}` : null,
    event.price != null ? `가격 ${event.price.toLocaleString("ko-KR")}` : null,
    event.quantity != null ? `수량 ${event.quantity.toLocaleString("ko-KR")}` : null,
  ].filter(Boolean);
  return { title, body: [subject, ...detail, event.message].filter(Boolean).join(" · ") };
}

/**
 * 대시보드 폴링 결과에서 새 알림 이벤트만 고른다. 첫 호출은 기준선만 잡고 아무것도 돌려주지 않아
 * 화면을 처음 열 때 과거 이벤트가 쏟아지지 않는다. 첫 폴링이 빈 배열이어도 기준선(0)을 확정해, 그 직후
 * 처음 들어오는 실제 알림이 기준선으로 삼켜지지 않는다. 순번은 숫자로 비교한다(문자열 정렬 금지).
 */
export function pickFreshAlerts(
  events: readonly WatchBotEvent[] | undefined,
  cursor: AlertCursor,
): { fresh: WatchBotEvent[]; cursor: AlertCursor } {
  // 아직 대시보드를 받지 못했거나 구 백엔드(필드 없음)면 기준선을 정하지 않는다.
  if (events === undefined) return { fresh: [], cursor };
  const numbered = events.filter(
    (event): event is WatchBotEvent & { seq: number } => typeof event.seq === "number",
  );
  const maxSeq = numbered.reduce((max, event) => Math.max(max, event.seq), cursor.lastSeq);
  if (!cursor.initialized) {
    return { fresh: [], cursor: { initialized: true, lastSeq: maxSeq } };
  }
  const fresh = numbered
    .filter((event) => event.seq > cursor.lastSeq && event.alert_kind)
    .sort((a, b) => a.seq - b.seq);
  return { fresh, cursor: { initialized: true, lastSeq: maxSeq } };
}
