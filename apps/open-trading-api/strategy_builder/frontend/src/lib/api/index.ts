/**
 * API Module Exports
 */

// Client
export {
  apiGet,
  apiPost,
  apiDelete,
  ApiError,
  type ApiResponse,
  type LogEntry,
} from "./client";

// Auth
export {
  login,
  getAuthStatus,
  logout,
  switchMode,
} from "./auth";

// Symbols
export {
  searchSymbols,
  getMasterStatus,
  collectMasterFiles,
} from "./symbols";

// Account
export {
  getAccountInfo,
  getHoldings,
  getBalance,
  getBuyableAmount,
} from "./account";

// Strategies
export {
  listStrategies,
  listStrategyTemplates,
  getStrategyTemplate,
  executeStrategy,
  type StrategiesListResponse,
  type StrategyTemplateSummary,
  type StrategyTemplateDetail,
  type StrategyTemplatesResponse,
  type StrategyTemplateDetailResponse,
} from "./strategies";

export {
  listBuilderCustomStrategies,
  mutateBuilderCustomStrategy,
  listExecuteWorkspaceStocks,
  syncExecuteWorkspaceStocks,
  type WorkspaceStockEntry,
  type BuilderCustomStrategiesPayload,
  type WorkspaceStocksPayload,
} from "./workspace-state";

export {
  getWatchBotDashboard,
  listWatchBotJobs,
  getWatchBotJob,
  upsertWatchBotJob,
  deleteWatchBotJob,
  startWatchBotJob,
  stopWatchBotJob,
  runWatchBotJobNow,
  getWatchBotStockDetail,
  getWatchBotKillSwitch,
  setWatchBotKillSwitch,
  getWatchBotSettings,
  updateWatchBotSettings,
} from "./watch-bot";

// Orders
export {
  executeOrder,
  getOrdersAccount,
  clearAccountCache,
  getPendingOrders,
  cancelOrder,
  modifyOrder,
  type OrderResponse,
  type OrderAccountInfo,
  type OrderAccountInfo as OrdersAccountInfo,
  type HoldingItem,
  type PendingOrder,
  type PendingOrdersResponse,
  type CancelOrderRequest,
  type CancelOrderResponse,
  type ModifyOrderRequest,
  getOrderBuyable,
} from "./orders";

// Market
export {
  getOrderbook,
  getCurrentPrice,
  type OrderbookData,
  type OrderbookResponse,
  type PriceData,
  type PriceResponse,
} from "./market";

export {
  RealtimeSocket,
  type RealtimeMessage,
  type RealtimeSocketHandlers,
  listRealtimeCatalog,
  type RealtimeCatalogEntry,
  type RealtimeCatalogResponse,
  type RealtimeCatalogQuery,
} from "./realtime";

// Order reconcile (국장·미장 공용 읽기 전용 상태 + 관리자 종결·재개)
export {
  getOrderReconcileStatus,
  refreshOrderReconcile,
  getAdminOrderReconcileOperations,
  runAdminOrderReconcile,
  closeOrderReconcileOperation,
  resumeOrderReconcile,
  type OrderReconcileStatus,
  type ReconcileOperationDTO,
  type AdminOrderReconcileResponse,
  type ReconcileCloseBody,
  type ReconcileResumeBody,
} from "./order-reconcile";

// Generated registry-backed SDK
export * as generatedApi from "./generated";