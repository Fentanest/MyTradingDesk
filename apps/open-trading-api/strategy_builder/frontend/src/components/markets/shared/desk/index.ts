/**
 * 공용 데스크 컴포넌트 진입점.
 *
 * 현재 소비자: `/markets`, `/markets/overseas-stock` 정식 데스크.
 * 다음 소비자: `DomesticMainDesktopBoard` / `OverseasMainDesktopBoard` —
 * 이미 `orderbookProps` / `technicalProps` 슬롯 번들을 쓰고 있으므로,
 * 그 번들을 여기 props 모양에 맞추면 그대로 흡수된다.
 */

export * from "./types";
export * from "./presentation";
// 빈 상태 프리미티브 — 목업을 걷어낸 자리의 스켈레톤/실패/미제공 표시 규약.
export * from "./DeskEmptyState";
// 패널 단위 에러 경계 — 한 패널의 렌더 예외를 그 패널 자리에서만 멈춘다.
export * from "./DeskPanelBoundary";
export * from "./DeskPanels";
export * from "./DeskChartPanel";
export * from "./DeskFeaturePanels";
export * from "./DeskFlowPanel";
export * from "./DeskFinancialsPanel";
export * from "./DeskSeriesChart";
export * from "./DeskResizable";
export * from "./useChartTooltip";
export * from "./DeskAccountPanel";
export * from "./DeskLayout";
export * from "./DeskTradePanel";
export { default as DeskPage } from "./DeskPage";
export * from "./DeskSettingsModal";
// 라이브 어댑터 계층 — 국장/미장 공용 계약(useDeskLiveData + kr/us 어댑터).
export * from "./live";
