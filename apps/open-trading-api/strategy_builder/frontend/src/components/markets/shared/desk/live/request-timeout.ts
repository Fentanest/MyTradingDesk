/** 데스크 REST 한 건의 상한. 폴백 사슬 전체가 아니라 매 시도마다 새로 적용한다. */
export const DESK_HTTP_TIMEOUT_MS = 20_000;
/** 미장 차트: 코어 전체 32초 < 게이트웨이 35초 < 브라우저 40초. */
export const US_CHART_HTTP_TIMEOUT_MS = 40_000;

export function deskDomainTimeoutMs(market: string, domain: string): number {
  return market === "us" && ["candles", "intraday", "technical"].includes(domain)
    ? US_CHART_HTTP_TIMEOUT_MS : DESK_HTTP_TIMEOUT_MS;
}

function abortError(): Error {
  return Object.assign(new Error("요청이 취소되었습니다"), { name: "AbortError" });
}

function timeoutError(timeoutMs: number): Error {
  return Object.assign(new Error(`HTTP 요청이 ${timeoutMs}ms 안에 완료되지 않았습니다`), {
    name: "TimeoutError",
  });
}

/**
 * 호출자 취소 신호와 요청별 타이머를 AbortController 하나로 합성한다.
 * `AbortSignal.any`를 쓰지 않아 구형 모바일 Safari에서도 같은 경로로 동작한다.
 * 요청 구현이 signal을 무시해도 abort race가 먼저 reject하므로 폴의 inFlight가 풀린다.
 */
export async function withDeskRequestTimeout<T>(
  parentSignal: AbortSignal | undefined,
  request: (signal: AbortSignal) => Promise<T>,
  timeoutMs = DESK_HTTP_TIMEOUT_MS,
): Promise<T> {
  if (parentSignal?.aborted) throw abortError();

  const controller = new AbortController();
  let rejection: Error = timeoutError(timeoutMs);
  let rejectAbort!: (error: Error) => void;
  const aborted = new Promise<never>((_, reject) => {
    rejectAbort = reject;
  });
  const onControllerAbort = () => rejectAbort(rejection);
  const onParentAbort = () => {
    rejection = abortError();
    controller.abort();
  };
  controller.signal.addEventListener("abort", onControllerAbort, { once: true });
  parentSignal?.addEventListener("abort", onParentAbort, { once: true });
  const timer = setTimeout(() => {
    rejection = timeoutError(timeoutMs);
    controller.abort();
  }, timeoutMs);

  try {
    return await Promise.race([request(controller.signal), aborted]);
  } finally {
    clearTimeout(timer);
    controller.signal.removeEventListener("abort", onControllerAbort);
    parentSignal?.removeEventListener("abort", onParentAbort);
  }
}

/** 공유 single-flight 요청은 실제 요청을 끊지 않고 이 소비자의 대기만 끝낸다. */
export async function waitForDeskRequest<T>(
  promise: Promise<T>,
  signal?: AbortSignal,
): Promise<T> {
  if (!signal) return promise;
  if (signal.aborted) throw abortError();
  let rejectAbort!: (error: Error) => void;
  const aborted = new Promise<never>((_, reject) => {
    rejectAbort = reject;
  });
  const onAbort = () => rejectAbort(abortError());
  signal.addEventListener("abort", onAbort, { once: true });
  try {
    return await Promise.race([promise, aborted]);
  } finally {
    signal.removeEventListener("abort", onAbort);
  }
}
