import type { WatchBotBrokerStopProtection as Protection } from "@/types/watch-bot";

export type BrokerStopKind = "protected" | "checking" | "gap" | "unknown";
export interface BrokerStopView {
  kind: BrokerStopKind;
  label: string;
  detail: string;
  /** 원문 사유 코드. 화면 텍스트에는 쓰지 않고 title 속성(진단)에만 둔다. */
  diagnostic?: string;
}

const REASON_TEXT: Record<string, string> = {
  awaiting_exit_settlement: "매도 체결·취소 확인 중",
  remaining_quantity_unverified: "남은 보유 수량을 확인하지 못했습니다",
  reattach_waiting_for_session: "주문 가능한 세션을 기다리고 있습니다",
  reattach_session_unavailable: "주문 세션 종료로 재부착하지 못했습니다",
  reattach_deferred: "재부착이 보류되었습니다",
  reattach_rejected: "증권사가 재부착 주문을 거절했습니다",
  reattach_failed: "보호 주문을 재부착하지 못했습니다",
  reattach_unconfirmed: "재부착 주문의 접수 여부를 확인 중입니다",
  broker_rejected: "증권사가 주문을 거절했습니다",
  cancel_quantity_unverified: "취소 수량을 확인하지 못했습니다",
  order_input_expired: "주문 입력 유효 시간이 지났습니다",
  order_session_unavailable: "주문 가능한 세션이 아닙니다",
  ratchet_target_breached: "현재가가 상향 손절 조건가 아래로 내려가 재등록을 중단했습니다",
  ratchet_session_rollover: "거래일이 바뀌어 상향 손절을 재등록하지 못했습니다",
  ratchet_restore_rejected: "증권사가 상향 손절 재등록을 거절했습니다",
  ratchet_live_price_unavailable: "신선한 현재가를 확인할 수 없어 상향 손절 재등록을 중단했습니다",
  ratchet_position_changed: "보유 수량 또는 소유 상태가 바뀌어 상향 손절을 재등록하지 못했습니다",
};

const TRIGGER_SOURCE_TEXT: Record<string, string> = {
  explicit: "명시값",
  stop_loss: "전략 손절",
  stop_loss_atr: "ATR",
  trailing_stop: "추적",
};

export interface ActiveBrokerStopHint {
  order_no?: string | null;
  trigger_price?: number | null;
  limit_price?: number | null;
  trigger_source?: string | null;
}

/** W3: 증권사 보호 주문 사용 시 명시 손절가 공란/입력 안내 문구. */
export function brokerStopDerivationNotice(
  useBrokerStop: boolean,
  protectiveStopPrice: number | null | undefined,
): string | null {
  if (!useBrokerStop) return null;
  if (typeof protectiveStopPrice === "number" && Number.isFinite(protectiveStopPrice) && protectiveStopPrice > 0) {
    return "명시 손절가가 전략 규칙 도출값보다 우선 적용됩니다.";
  }
  return "명시 손절가가 비어 있어 신규 진입 시 전략 규칙(전략 손절·ATR·추적)에서 증권사 손절가를 자동 도출합니다.";
}

function triggerSourceLabel(source: string | null | undefined): string | null {
  const key = source?.trim();
  if (!key) return null;
  return TRIGGER_SOURCE_TEXT[key] ?? null;
}
/** 알려진 코드는 한국어, 모르는 코드는 숨기지 않고 「기타 사유」로 표시한다. */
function reasonText(reason: string) {
  return REASON_TEXT[reason] ?? "기타 사유";
}

/** 확정된 수량만 보여 준다. 미확정은 초기 수량·0 으로 채우지 않는다. */
function quantityText(quantity: number | null | undefined) {
  return typeof quantity === "number" ? `${quantity}주` : "수량 미확정";
}

/**
 * 코어 공개 상태만 읽는 순수 함수. 같은 입력은 항상 같은 문구라
 * 배경 폴링이 문구를 바꾸지 않는다. `raw` 등 알 수 없는 필드는 읽지 않는다.
 */
export function brokerStopProtectionView(
  state: Protection | null | undefined,
  ownershipMismatch = false,
  activeStop?: ActiveBrokerStopHint | null,
): BrokerStopView | null {
  if (!state) {
    if (activeStop?.order_no && typeof activeStop.trigger_price === "number" && activeStop.trigger_price > 0) {
      const source = triggerSourceLabel(activeStop.trigger_source);
      const limit = typeof activeStop.limit_price === "number" && activeStop.limit_price > 0
        ? activeStop.limit_price
        : activeStop.trigger_price;
      const prices = `조건가 ${activeStop.trigger_price} · 지정가 ${limit}`;
      return {
        kind: "protected",
        label: "보호 중",
        detail: source ? `근거 ${source} · ${prices}` : prices,
      };
    }
    return null;
  }
  const protectionText = state.protection_text?.trim();
  const isRatchetTerminal = state.phase === "Terminal"
    && !!state.reason?.startsWith("ratchet_")
    && !!protectionText;
  if (state.phase === "Terminal" && !isRatchetTerminal && state.owner_ack?.cancelled_quantity !== 0) {
    return null;
  }
  const prices = `조건가 ${state.stop.trigger_price} · 지정가 ${state.stop.limit_price}`;
  const confirmed = state.owner_ack?.cancelled_quantity;
  if (isRatchetTerminal && state.reason) {
    return {
      kind: "gap",
      label: "손절 미부착",
      detail: `${reasonText(state.reason)} · ${protectionText} · ${prices}`,
      diagnostic: state.reason,
    };
  }
  if (state.phase === "Terminal") {
    return { kind: "gap", label: "보호 공백 · 잔량 0", detail: "보호할 잔량이 없습니다" };
  }
  if (state.phase === "Active") {
    const source = triggerSourceLabel(state.trigger_source ?? activeStop?.trigger_source);
    return {
      kind: "protected",
      label: "보호 중",
      detail: source
        ? `${quantityText(state.stop.ordered)} · 근거 ${source} · ${prices}`
        : `${quantityText(state.stop.ordered)} · ${prices}`,
    };
  }
  const reason = state.reason;
  if (reason && (protectionText || reason === "remaining_quantity_unverified" || reason === "awaiting_exit_settlement" || reason.startsWith("reattach_"))) {
    const protection = protectionText || (state.phase === "Gap" && (
      reason === "reattach_rejected" || reason === "reattach_failed" || reason === "reattach_session_unavailable"
    ) ? "감시형 손절 유지" : "보호 없음 · 확인 대기");
    return {
      kind: "gap",
      label: "손절 미부착",
      detail: `${reasonText(reason)} · ${protection} · ${prices}`,
      diagnostic: reason,
    };
  }
  if (ownershipMismatch) {
    return { kind: "gap", label: "보호 공백 · 소유 불일치", detail: `${quantityText(confirmed)} · 자동 복원 보류` };
  }
  if (state.phase === "RestoreDue" && state.waiting_for_session) {
    return { kind: "gap", label: "보호 공백 · 세션 종료", detail: `${quantityText(confirmed)} · 복원 의무 유지 · ${prices}` };
  }
  if (state.phase === "Gap" || state.phase === "RestoreDue") {
    return {
      kind: "gap",
      label: state.reason === "broker_rejected" ? "보호 공백 · 거절 유지" : "보호 공백 · 복원 대기",
      detail: `${quantityText(confirmed)} · ${prices}${state.reason ? ` · ${reasonText(state.reason)}` : ""}`,
      diagnostic: state.reason ?? undefined,
    };
  }
  if (state.phase === "CancelUnknown" && state.reason === "cancel_quantity_unverified") {
    return { kind: "gap", label: "보호 공백 · 수량 미확정", detail: "취소 수량 확인 중 · 주문 보류" };
  }
  if (state.phase === "RestorePending") {
    return { kind: "unknown", label: "복원 미확정", detail: `${quantityText(confirmed)} · 접수 확인 중 · ${prices}` };
  }
  return { kind: "checking", label: "확인 중", detail: `${quantityText(confirmed)} · ${prices}` };
}

export function WatchBotBrokerStopProtection({
  state,
  ownershipMismatch,
  activeStop,
}: {
  state?: Protection | null;
  ownershipMismatch?: boolean;
  activeStop?: ActiveBrokerStopHint | null;
}) {
  const view = brokerStopProtectionView(state, ownershipMismatch, activeStop);
  if (!view) return null;
  return (
    <div className="ds-caption" data-broker-stop={view.kind} title={view.diagnostic}>
      <strong>{view.label}</strong> · {view.detail}
    </div>
  );
}
