/**
 * 종목요약 전용 bounded retry.
 *
 * 게이트웨이는 현재가를 정상 응답하면서 펀더멘털만 unavailable로 표시할 수 있다.
 * HTTP 성공만 보고 공유 캐시에 두면 PER/PBR이 다음 폴까지 빈 채 남으므로 그 상태만
 * 400ms→800ms로 두 번 재조회한다. 일반 오류·다른 도메인은 이 재시도를 공유하지 않으며,
 * 마지막 unavailable 응답과 사유는 그대로 화면에 전달한다.
 */

type FundamentalsAwareEnvelope = {
  status: string;
  data?: { fundamentals_unavailable?: boolean };
};

type RetryOptions = {
  delays?: readonly number[];
  signal?: AbortSignal;
  wait?: (delayMs: number, signal?: AbortSignal) => Promise<void>;
};

function abortError(): Error {
  return Object.assign(new Error("요청이 취소되었습니다"), { name: "AbortError" });
}

async function waitForBackoff(delayMs: number, signal?: AbortSignal): Promise<void> {
  if (signal?.aborted) throw abortError();
  await new Promise<void>((resolve, reject) => {
    const timer = setTimeout(resolve, delayMs);
    const onAbort = () => {
      clearTimeout(timer);
      reject(abortError());
    };
    signal?.addEventListener("abort", onAbort, { once: true });
    if (signal) {
      setTimeout(() => signal.removeEventListener("abort", onAbort), delayMs);
    }
  });
}

export async function retryUnavailableFundamentals<T extends FundamentalsAwareEnvelope>(
  request: (attempt: number) => Promise<T>,
  options: RetryOptions = {},
): Promise<T> {
  const delays = options.delays ?? [400, 800];
  const wait = options.wait ?? waitForBackoff;
  let response = await request(0);
  for (let attempt = 0; attempt < delays.length; attempt += 1) {
    if (response.status !== "success" || !response.data?.fundamentals_unavailable) {
      return response;
    }
    await wait(delays[attempt], options.signal);
    response = await request(attempt + 1);
  }
  return response;
}
