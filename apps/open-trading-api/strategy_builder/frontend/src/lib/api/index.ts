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
  syncBuilderCustomStrategies,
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
  type AccountInfo as OrdersAccountInfo,
  type HoldingItem,
  type PendingOrder,
  type PendingOrdersResponse,
  type CancelOrderRequest,
  type CancelOrderResponse,
  type ModifyOrderRequest,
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

// Generated registry-backed SDK
export * as generatedApi from "./generated";
