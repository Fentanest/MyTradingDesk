/** 국장 관심종목 저장 항목(게이트웨이 config 와 같은 모양). */
export interface WatchlistEntrySeed {
  code: string;
  name: string;
  exchange: "kospi" | "kosdaq" | null;
  exchange_name: string;
  /** Read-only comparison supplied by the current domestic symbol catalog. */
  symbol_verified?: boolean;
}
