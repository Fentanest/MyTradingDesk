import { createListenerHub } from "@/generated/frontend-shared/utils/listener-hub";

/** 실행 계좌는 서버의 broker/profile 쌍으로 식별한다. 계좌번호는 저장하지 않는다. */
const memory = new Map<string, number>();
const listeners = createListenerHub();
export const ORDER_RESULT_LOCK_MESSAGE = "결과 미확정 주문이 있습니다 · 주문 내역을 확인한 뒤 다시 주문하세요";
export function orderResultLockKey(broker: string, profile: string, market: string, code: string) {
  return `desk-order-result:${JSON.stringify([broker, profile, market, code.trim().toUpperCase()])}`;
}
export function readOrderResultLock(key: string): number {
  if (memory.has(key)) return memory.get(key)!;
  try { return Number(window.sessionStorage.getItem(key)) || 0; } catch { return 0; }
}
export function subscribeOrderResultLock(listener: () => void) {
  return listeners.subscribe(listener);
}
function write(key: string, value: number) {
  memory.set(key, value);
  try {
    if (value) window.sessionStorage.setItem(key, String(value));
    else window.sessionStorage.removeItem(key);
  } catch { /* 저장 불가 시 이 페이지의 메모리 잠금을 유지한다. */ }
  listeners.notify();
}
export function lockOrderResult(key: string) {
  write(key, Math.max(Date.now(), readOrderResultLock(key) + 1));
}
export function clearOrderResultLock(key: string, checkedVersion: number) {
  // 조회 도중 새 미확정 결과가 발생하면 그 잠금은 해제하지 않는다.
  if (checkedVersion && readOrderResultLock(key) === checkedVersion) write(key, 0);
}
