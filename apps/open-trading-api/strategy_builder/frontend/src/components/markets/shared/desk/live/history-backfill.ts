/** A successful pending read, distinct from an HTTP/provider failure. */
export class HistoryBackfillPending extends Error {
  constructor(received?: number) {
    super(`과거 봉 채우는 중${Number.isSafeInteger(received) && received! > 0 ? ` · 이번 응답 ${received}봉` : ""} · 자동 확인 중`);
    this.name = "HistoryBackfillPending";
  }
}
