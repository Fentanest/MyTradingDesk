/** 공용 취소 오류/리스너 — AbortSignal 처리 4곳 중복 통합. */

export function abortError(message = "요청이 취소되었습니다"): Error {
  return Object.assign(new Error(message), { name: "AbortError" });
}

/**
 * abort 리스너를 등록하고 해제 함수를 돌려준다.
 * 이미 취소된 신호면 즉시 1회 호출한다.
 */
export function onAbort(
  signal: AbortSignal | undefined,
  handler: () => void,
): () => void {
  if (!signal) return () => {};
  if (signal.aborted) {
    handler();
    return () => {};
  }
  signal.addEventListener("abort", handler, { once: true });
  return () => signal.removeEventListener("abort", handler);
}
