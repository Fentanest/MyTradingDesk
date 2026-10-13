/**
 * 라이브 어댑터 계층 진입점.
 *
 * `types.ts` 의 `DeskLiveAdapter` 가 국장/미장 공용 계약이고, `kr.ts`/`us.ts`
 * 가 시장별 구현이다. 데스크와 포트폴리오가 아래 공개 API 를 소비한다.
 * 어댑터 내부의 domain-factories/session-overlay 는 여기서 재수출하지 않는다.
 */

export * from "./types";
// 시장 규칙과 어댑터 선택은 각각 하위 모듈의 싱글턴을 그대로 노출한다.
// 하위 모듈은 이 진입점을 역으로 import 하지 않는다.
export { KR_RULES, US_RULES, marketRulesFor } from "./market-rules";
export { deskLiveAdapterFor } from "./registry";
export { krDeskLiveAdapter } from "./kr";
export { usDeskLiveAdapter } from "./us";
// 화면이 쓰는 스트림 생사 판정은 상수가 아니라 `live.quoteStreamAlive` /
// `live.bookStreamAlive` 다 — 훅이 0.5초 하트비트로 계산해 내려준다(소비자가
// 렌더에서 `Date.now()` 를 읽으면 렌더가 불순해진다). 상수는 훅 내부 전용.
export { useDeskLiveData } from "./useDeskLiveData";
export { deskPortfolioQuoteCodes, revalueDeskPortfolio } from "./account-live";
export {
  createQuoteOnlyStore,
  expectedQuoteAxis,
  useQuoteOnlyStream,
  type QuoteOnlySnapshot,
} from "./useQuoteOnlyStream";
export {
  bucketCandles,
  buildDeskIndicators,
  buildDeskTechnical,
  weightedMovingAverage,
} from "./indicators";
// `openDeskTapeStream`(live/tape.ts)은 **삭제했다.** 선택 종목 1개짜리 체결 전용
// 연결이었는데, 미장에도 `openQuoteStream` 이 붙으면서 두 시장 모두 구독 전 종목
// 1연결에서 테이프를 만들게 됐다(같은 md:tick 을 두 연결로 받으면 순서 역전).
export { buildLsLadder, ladderSpread } from "./orderbook";
// 차트 라이브 봉 판정(순수) — 캔버스 갱신과 헤더 readout 이 같은 규칙을 쓴다.
export {
  chartIntervalMinutes,
  planLiveBar,
  type LiveBarPlan,
} from "./chart-bar";
export {
  createFlushBuffer,
  createTapeReducer,
  frameTimeLabel,
  openDeskSse,
  openLsQuoteStream,
  toLsQuoteFrame,
  DESK_STREAM_FLUSH_MS,
} from "./stream";
// 스파크라인 계열 규칙(세션 정합 백필 시드) — 순수 함수만 공개한다.
export {
  downsampleSpark,
  sparkSeries,
  SPARK_SEED_MAX_POINTS,
  type SparkEntry,
  type SparkSeed,
  type SparkSeedResult,
} from "./spark";
// context-service 패널 매퍼 — 전부 **국장/미장 공용 1개**다(시장 분기는 파라미터
// 하나). 데스크 어댑터 kr.ts/us.ts 가 같은 함수를 호출한다.
export { fetchContextFinancials } from "./financials";
export { fetchContextHeadlines } from "./headlines";
export { fetchContextCommunity } from "./community";
export { fetchContextStockInfo } from "./stock-info";
export {
  contextAnalysisDate,
  loadContextPanel,
  panelEntries,
  panelNotes,
  type ContextMarket,
  type ContextPanelName,
} from "./context-panel";
