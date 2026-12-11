import type { MarketId } from "../types";
import type { DeskAccount, DeskCandle, DeskHolding, DeskOrder } from "../types";
import type { RecordedTrendHistoryData } from "@/lib/api/trend-recorder";
import { buildDeskTechnical } from "./indicators";
import { screenText } from "@/lib/api/client";
import type { ApiResponse } from "@/lib/api/client";
import { getAccountInfo } from "@/lib/api/account";
import type {
  DeskDomainPatch,
  DeskLiveOverlay,
  DeskIntradayHistoryResult,
  DeskLiveContext,
  DeskMarketRules,
  DeskLiveStreamContext,
  DeskNoticeContext,
  DeskOrderNotice,
} from "./types";
import { errorMessage } from "./types";

/** The primary read remains authoritative; optional account metadata can fail independently. */
export function fetchAccountSources<T>(load: () => Promise<T>) {
  return Promise.all([load(), getAccountInfo().catch(() => null)] as const);
}

/** Source totals override holding sums, including an explicitly unknown (null) total. */
type DeskAccountInput = Omit<DeskAccount, "mode" | "accountNo" | "productCode" | "evalAmount"> & {
  evalAmount?: number | null;
};

/** Read-only account pipeline. Adapters supply normalized fields, currency and query state. */
export async function fetchDeskAccount<T>(
  load: () => Promise<T>,
  decode: (response: T, info: Awaited<ReturnType<typeof getAccountInfo>> | null) => {
    account: DeskAccountInput;
    rows: (Omit<DeskHolding, "weight"> & { orderableQty?: number })[];
    selected: string;
    orderableQty?: number;
    partialNote: string;
  },
): Promise<DeskDomainPatch> {
  const [response, info] = await fetchAccountSources(load);
  const input = decode(response, info);
  const { totalEval, holdings } = mapAccountHoldings(input.rows, row => row.evalAmount, row => row);
  return buildAccountPatch({
    account: {
      ...input.account,
      evalAmount: input.account.evalAmount === undefined ? totalEval : input.account.evalAmount,
      mode: "실전",
      accountNo: info?.data?.account_no_full ?? info?.data?.account_no ?? "—",
      productCode: info?.data?.prod_code,
    },
    holdings,
    selected: input.selected,
    orderableQty: input.orderableQty,
    partialNote: input.partialNote,
  });
}

export type DeskOrderRead<T> = {
  rows: T[] | null;
  error: unknown;
  unsupported?: boolean;
  cachedAt?: string;
};

/** Broker field names, status evidence and venue metadata are decoded by the adapter. */
export type DeskOrderInput = Omit<DeskOrder, "priceType" | "price"> & { orderPrice: number };

export function mapDeskOrder(input: DeskOrderInput): DeskOrder {
  const { time, orderPrice, ...fields } = input;
  return {
    ...fields,
    time: orderTimeLabel(time),
    priceType: orderPrice > 0 ? "지정가" : "시장가",
    price: orderPrice > 0 ? orderPrice : null,
  };
}

/** Unknown quantities never establish a fill; rejection evidence takes precedence. */
export function pendingDeskOrderStatus(input: {
  qty: number | null; filledQty: number | null; openQty: number | null; rejected?: boolean;
}): DeskOrder["status"] {
  if (input.rejected) return "거부";
  if (input.filledQty != null && input.openQty != null && input.filledQty > 0 && input.openQty > 0) return "부분체결";
  if (input.openQty === 0 && input.qty != null && input.qty > 0) return "체결";
  return "접수";
}

/** One parallel read/normalize/merge pipeline; source envelopes stay adapter inputs. */
export async function fetchDeskOrders<P, H>(config: {
  pending: () => Promise<DeskOrderRead<P>>;
  history: () => Promise<DeskOrderRead<H>>;
  decodePending: (row: P) => DeskOrderInput;
  decodeHistory: (row: H) => DeskOrderInput;
  authPatch?: (pendingError: unknown, historyError: unknown) => DeskDomainPatch | undefined;
  timeLabel: (pending: DeskOrderRead<P>, history: DeskOrderRead<H>) => string;
  partialNote: (pendingError: unknown, historyError: unknown) => string | undefined;
}): Promise<DeskDomainPatch> {
  const read = async <T,>(load: () => Promise<DeskOrderRead<T>>): Promise<DeskOrderRead<T>> => {
    try { return await load(); }
    catch (error) { return { rows: null, error }; }
  };
  const [pending, history] = await Promise.all([read(config.pending), read(config.history)]);
  const auth = config.authPatch?.(pending.error, history.error);
  if (auth) return auth;
  requireDeskOrderRows(pending, history);
  return buildOrdersPatch({
    orders: mergeOrderRows(history.rows, pending.rows,
      row => mapDeskOrder(config.decodeHistory(row)), row => mapDeskOrder(config.decodePending(row))),
    pendingError: pending.error,
    historyError: history.error,
    historyUnsupported: history.unsupported,
    timeLabel: config.timeLabel(pending, history),
    partialNote: config.partialNote(pending.error, history.error),
  });
}

/** Decoders retain partial rows or reject stale envelopes before reaching this common guard. */
export function requireDeskOrderRows(
  pending: { rows: unknown[] | null; error: unknown },
  history: { rows: unknown[] | null; error: unknown },
): void {
  if (pending.error && history.error && !pending.rows && !history.rows) throw pending.error;
}

/** Read-only account mapping. Source requests and broker fields stay in the adapters. */
export function mapAccountHoldings<T>(
  rows: T[],
  evalAmount: (row: T) => number | null,
  map: (row: T) => Omit<DeskHolding, "weight">,
): { totalEval: number | null; holdings: DeskHolding[] } {
  const totalEval = rows.reduce<number | null>((sum, row) => {
    const amount = evalAmount(row);
    return sum === null || amount === null ? null : sum + amount;
  }, 0);
  const holdings = rows.map((row) => ({
    ...map(row),
    weight: totalEval === null ? null : totalEval > 0 ? Math.round((evalAmount(row)! / totalEval) * 1000) / 10 : 0,
  }));
  return { totalEval, holdings };
}

export function buildAccountPatch(config: {
  account: DeskAccount;
  holdings: (DeskHolding & { orderableQty?: number })[];
  selected: string;
  orderableQty?: number;
  partialNote: string;
}): DeskDomainPatch {
  const mine = config.holdings.find((holding) => holding.code === config.selected);
  return {
    overlay: {
      account: config.account,
      // orderableQty is normalized position metadata, not a holding wire field.
      holdings: config.holdings.map(holding => {
        const row = { ...holding };
        delete row.orderableQty;
        return row;
      }),
      myPosition: mine
        ? {
            ...(config.account.stale ? { stale: true } : {}),
            qty: mine.qty,
            orderableQty: config.orderableQty ?? mine.orderableQty ?? mine.qty,
            avgPrice: mine.avgPrice,
            lastPrice: mine.lastPrice,
            pnl: mine.pnl,
            pnlRate: mine.pnlRate,
          }
        : null,
    },
    partialNote: config.partialNote,
  };
}

/** History first, then pending rows overwrite matching IDs (order number + venue); anonymous rows survive. */
export function mergeOrderRows<H, P>(
  historyRows: H[] | null,
  pendingRows: P[] | null,
  mapHistory: (row: H) => DeskOrder,
  mapPending: (row: P) => DeskOrder,
): DeskOrder[] {
  const byNo = new Map<string, DeskOrder>();
  const noId: DeskOrder[] = [];
  const put = (order: DeskOrder) => {
    if (!(order.orderNo && order.orderDate)) { noId.push(order); return; }
    const baseKey = `${order.orderDate}:${order.code ?? ""}:${order.orderNo}`;
    const venue = order.orderVenue?.trim().toUpperCase();
    // KIS SOR 분할 주문은 같은 주문번호가 거래소(KRX·NXT)별 행으로 온다 — 거래소별로 모두 보존한다.
    // 분할이 아닌 주문은 이력·미체결 조회가 거래소 표기를 달리해도 같은 주문이므로 기존처럼 한 행으로 합친다.
    if (!order.splitVenues || !venue) { byNo.set(baseKey, order); return; }
    // 분할 행이 들어오면 거래소 없이 합쳐져 있던 이력 행은 대체한다.
    byNo.delete(baseKey);
    byNo.set(`${baseKey}:${venue}`, order);
  };
  for (const row of historyRows ?? []) put(mapHistory(row));
  for (const row of pendingRows ?? []) put(mapPending(row));
  // Both adapters request today's rows and use HH:MM:SS labels.
  return [...byNo.values(), ...noId].sort((a, b) => `${b.orderDate ?? ""} ${b.time}`.localeCompare(`${a.orderDate ?? ""} ${a.time}`));
}

/** Authentication and failure policy run in the adapter before this result assembly. */
export function buildOrdersPatch(config: {
  orders: DeskOrder[];
  pendingError?: unknown;
  historyError: unknown;
  historyUnsupported?: boolean;
  timeLabel: string;
  partialNote: string | undefined;
}): DeskDomainPatch {
  return {
    retainOrders: Boolean(config.pendingError || config.historyError),
    overlay: {
      orders: config.orders,
      orderMeta: {
        authRequired: false,
        syncing: false,
        ...(config.pendingError ? {
          pendingStatus: { phase: "failed" as const, reason: `미체결 확인 중 — ${errorMessage(config.pendingError, "조회 실패")}` },
        } : {}),
        // The live hook owns noticeConnected; polling must not overwrite it.
        syncedAt: `${config.timeLabel} ${config.pendingError || config.historyError ? "일부 조회 확인 중" : "동기화"}`,
      },
      orderHistory: config.historyUnsupported
        ? { phase: "unsupported", reason: "이 계좌는 주문 이력 조회를 지원하지 않습니다" }
        : config.historyError
        ? {
            phase: "failed",
            reason: `당일 이력 조회 실패 — ${errorMessage(config.historyError, "조회 실패")}`,
          }
        : { phase: "live" },
    },
    partialNote: config.partialNote,
  };
}

/** Same response/empty/failure policy; identity, session and clock are source inputs. */
export async function fetchRecordedTrendHistory(
  load: () => Promise<ApiResponse<RecordedTrendHistoryData>>,
  minuteLabel: (timestamp: number) => string,
  failureLabel: string,
): Promise<DeskIntradayHistoryResult> {
  const response = await load();
  if (response.status !== "success" || !response.data) {
    throw new Error(screenText(response.message, failureLabel));
  }
  return mapRecordedTrendHistory(response.data, minuteLabel);
}

/** Map the common recorded-history DTO without borrowing live points or volume. */
export function mapRecordedTrendHistory(
  data: RecordedTrendHistoryData,
  minuteLabel: (timestamp: number) => string,
): DeskIntradayHistoryResult {
  const selectedDate = data.selected_date ?? data.series?.date ?? null;
  const points = data.series
    ? data.series.points
        .filter((point) => Number.isFinite(point.timestamp) && point.price > 0)
        .map((point) => ({ t: minuteLabel(point.timestamp), value: point.price }))
    : null;
  return { dates: data.dates ?? [], selectedDate, points };
}

/** Source decoding stays in the adapter; both markets use the entire eligible daily window. */
export async function fetchTechnicalPatch(
  load: () => Promise<{ candles: DeskCandle[]; error?: string; partialNote?: string }>,
  fmt: DeskMarketRules["fmt"],
): Promise<DeskDomainPatch> {
  const { candles, error, partialNote } = await load();
  if (candles.length < 30) throw new Error(error || "지표 계산에 필요한 일봉이 부족합니다");
  return { ...mapTechnicalPatch(candles, fmt), ...(partialNote !== undefined ? { partialNote } : {}) };
}

export function mapTechnicalPatch(
  daily: DeskCandle[],
  fmt: DeskMarketRules["fmt"],
): DeskDomainPatch {
  return { overlay: { technical: buildDeskTechnical(daily, fmt) } };
}

type AgentItem = {
  run_id: string;
  analysis_date: string;
  signal?: string | null;
  thesis?: { summary?: string | null } | null;
  structured_trade_plan?: { executive_summary?: string | null } | null;
  trade_plan?: { executive_summary?: string | null } | null;
};

export function orderTimeLabel(raw: string): string {
  const digits = raw.replace(/\D/g, "");
  if (digits.length >= 6) {
    return `${digits.slice(0, 2)}:${digits.slice(2, 4)}:${digits.slice(4, 6)}`;
  }
  return raw;
}

export function createAgentFetcher(config: {
  normalizeCode: (code: string) => string;
  emptyNote: string;
  lookup: (params: { ticker: string; limit: number }) => Promise<{ items?: AgentItem[] | null }>;
  reportPath: (runId: string) => string;
}): (ctx: DeskLiveContext) => Promise<DeskDomainPatch> {
  return async (ctx) => {
    const code = config.normalizeCode(ctx.code);
    const response = await config.lookup({ ticker: code, limit: 5 });
    const reports = (response.items ?? []).map((item) => {
      const signal = (item.signal ?? "").toUpperCase();
      const tone = signal.includes("BUY") || signal.includes("OVERWEIGHT") ? 1
        : signal.includes("SELL") || signal.includes("UNDERWEIGHT") ? -1 : 0;
      return {
        runId: item.run_id,
        date: item.analysis_date,
        signal: item.signal ?? "—",
        tone,
        summary: item.thesis?.summary ?? item.structured_trade_plan?.executive_summary ??
          item.trade_plan?.executive_summary ?? "",
        href: config.reportPath(item.run_id),
      };
    });
    return {
      overlay: { agentReports: reports },
      partialNote: reports.length === 0 ? config.emptyNote : undefined,
    };
  };
}

type ContextLoader = (market: MarketId, code: string, signal?: AbortSignal) => Promise<DeskDomainPatch>;
export function createContextFetchers(config: {
  market: MarketId;
  normalizeCode: (code: string) => string;
  news: ContextLoader;
  community: ContextLoader;
  stockInfo: ContextLoader;
  financials: ContextLoader;
}) {
  const fetchWith = (loader: ContextLoader) => (ctx: DeskLiveContext) =>
    loader(config.market, config.normalizeCode(ctx.code), ctx.signal);
  return {
    fetchNews: fetchWith(config.news),
    fetchCommunity: fetchWith(config.community),
    fetchStockInfo: fetchWith(config.stockInfo),
    fetchFinancials: fetchWith(config.financials),
  };
}

export function quoteStreamCodes(
  ctx: DeskLiveStreamContext,
  normalizeCode: (code: string) => string,
): string[] {
  return Array.from(new Set([...ctx.codes, ctx.code].map((code) => normalizeCode(code)).filter((code) => code.length > 0))).sort();
}

type NoticeOptions = {
  ctx: DeskNoticeContext;
  trId: string;
  normalizeCode: (code: string) => string;
  onNotice: (notice: DeskOrderNotice) => void;
  onStatus: (connected: boolean) => void;
};
export function createNoticeStream(config: {
  trIdForMode: (mode: DeskNoticeContext["mode"]) => string;
  normalizeCode: (code: string) => string;
  openStream: (options: NoticeOptions) => () => void;
}) {
  return (
    ctx: DeskNoticeContext,
    onNotice: (notice: DeskOrderNotice) => void,
    onStatus: (connected: boolean) => void,
  ): (() => void) => config.openStream({
    ctx,
    trId: config.trIdForMode(ctx.mode),
    normalizeCode: config.normalizeCode,
    onNotice,
    onStatus,
  });
}

/** Membership must not wait for live quote/identity requests before display restoration. */
export async function fetchDeskWatchlist<T>(load: () => Promise<{entries?:T[];status?:DeskLiveOverlay["watchlistStatus"]}>, decode:(entry:T)=>Omit<import("../types").DeskInstrument,"price"|"rate">):Promise<DeskDomainPatch> {
 const {entries,status}=await load();
 return {overlay:{...(entries?{watchlist:entries.map(entry=>({...decode(entry),price:null,rate:null,quoteDisplayOnly:true}))}:{}),watchlistStatus:status??{state:entries?.length?"ready":"empty"}}};
}
