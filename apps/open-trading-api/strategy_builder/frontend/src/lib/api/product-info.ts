import { apiGet } from "./client";
import { registerWebSessionCache } from "./web-session";

/**
 * 데스크 상품 정보 공용 클라이언트 — 국장·미장이 같은 응답을 쓴다.
 *
 * 서버(market-data.v1 위의 product-info)는 stock/etf/etn/elw/… 를 한 응답으로
 * 내보내고, 미지원 항목은 0 으로 메우지 않고 status 로 구분한다. 화면 타입은
 * 읽기 쉽게 camelCase 로 두고 경계에서 snake_case 응답을 옮긴다.
 */
export type DeskProductType =
  | "stock"
  | "etf"
  | "etn"
  | "elw"
  | "domestic_fo"
  | "overseas_fo"
  | "domestic_bond";

export type DeskProductSupportStatus = "supported" | "partial" | "unsupported";
export type DeskProductSnapshotNature = "rest_snapshot" | "catalog_only" | "none";
export type DeskProductFactStatus = "available" | "unavailable" | "unsupported";

export type DeskProductFact = {
  key: string;
  label: string;
  value: string;
  status: DeskProductFactStatus;
  note?: string;
};

export type DeskProductComponent = {
  code: string;
  name: string;
  weightPct?: string;
  price?: string;
  evalAmount?: string;
  changePct?: string;
};

export type DeskProductComponents = {
  status: "available" | "empty" | "unavailable" | "unsupported";
  items: DeskProductComponent[];
  note?: string;
};

export type DeskProductUnsupportedField = {
  key: string;
  label: string;
  reason: string;
};

export type DeskProductInfo = {
  market: "kr" | "us";
  symbol: string;
  productType: DeskProductType;
  productLabel: string;
  supportStatus: DeskProductSupportStatus;
  snapshotNature: DeskProductSnapshotNature;
  /** 업스트림 실제 조회 시각(UTC RFC3339). 캐시 히트에도 최초 조회 시각 그대로. */
  fetchedAt: string;
  sourceLabel: string;
  facts: DeskProductFact[];
  components: DeskProductComponents;
  unsupportedFields: DeskProductUnsupportedField[];
  /** 데스크 신규 주문 지원 여부(결정 3의 서버 단일 진실 원천). */
  orderSupported?: boolean;
  /** URL 직접 진입 시 헤더 종목명 폴백. */
  name?: string;
  notice?: string;
};

type RawDeskProductInfo = {
  market: "kr" | "us";
  symbol: string;
  product_type: DeskProductType;
  product_label: string;
  support_status: DeskProductSupportStatus;
  snapshot_nature: DeskProductSnapshotNature;
  fetched_at: string;
  source_label: string;
  facts?: Array<{
    key: string;
    label: string;
    value: string;
    status: DeskProductFactStatus;
    note?: string;
  }>;
  components?: {
    status: DeskProductComponents["status"];
    items?: Array<{
      code: string;
      name: string;
      weight_pct?: string;
      price?: string;
      eval_amount?: string;
      change_pct?: string;
    }>;
    note?: string;
  };
  unsupported_fields?: Array<{ key: string; label: string; reason: string }>;
  order_supported?: boolean;
  name?: string;
  notice?: string;
};

export function toDeskProductInfo(raw: RawDeskProductInfo): DeskProductInfo {
  return {
    market: raw.market,
    symbol: raw.symbol,
    productType: raw.product_type,
    productLabel: raw.product_label,
    supportStatus: raw.support_status,
    snapshotNature: raw.snapshot_nature,
    fetchedAt: raw.fetched_at,
    sourceLabel: raw.source_label,
    facts: (raw.facts ?? []).map((fact) => ({
      key: fact.key,
      label: fact.label,
      value: fact.value,
      status: fact.status,
      ...(fact.note ? { note: fact.note } : {}),
    })),
    components: {
      status: raw.components?.status ?? "empty",
      items: (raw.components?.items ?? []).map((item) => ({
        code: item.code,
        name: item.name,
        ...(item.weight_pct ? { weightPct: item.weight_pct } : {}),
        ...(item.price ? { price: item.price } : {}),
        ...(item.eval_amount ? { evalAmount: item.eval_amount } : {}),
        ...(item.change_pct ? { changePct: item.change_pct } : {}),
      })),
      ...(raw.components?.note ? { note: raw.components.note } : {}),
    },
    unsupportedFields: raw.unsupported_fields ?? [],
    ...(raw.order_supported != null ? { orderSupported: raw.order_supported } : {}),
    ...(raw.name ? { name: raw.name } : {}),
    ...(raw.notice ? { notice: raw.notice } : {}),
  };
}

type ProductInfoOptions = {
  productType?: DeskProductType;
  refresh?: boolean;
  signal?: AbortSignal;
};

type ProductInfoCacheEntry = { at: number; product: DeskProductInfo };
type ProductInfoSharedRequest = {
  controller: AbortController;
  consumers: number;
  finished: boolean;
  promise: Promise<DeskProductInfo>;
};

const PRODUCT_INFO_CACHE_TTL_MS = 30_000;
const productInfoCache = new Map<string, ProductInfoCacheEntry>();
const productInfoInflight = new Map<string, ProductInfoSharedRequest>();

registerWebSessionCache(() => {
  productInfoCache.clear();
  for (const request of productInfoInflight.values()) request.controller.abort();
  productInfoInflight.clear();
});

function productInfoKey(market: "kr" | "us", symbol: string, options: ProductInfoOptions): string {
  return `${market}:${symbol}:${options.productType ?? ""}`;
}

function abortError(): Error {
  return typeof DOMException !== "undefined"
    ? new DOMException("요청이 취소되었습니다", "AbortError")
    : Object.assign(new Error("요청이 취소되었습니다"), { name: "AbortError" });
}

function requestDeskProductInfo(
  market: "kr" | "us",
  symbol: string,
  options: ProductInfoOptions,
  signal?: AbortSignal,
): Promise<DeskProductInfo> {
  const params = new URLSearchParams({ market, symbol });
  if (options.productType) params.set("product_type", options.productType);
  if (options.refresh) params.set("refresh", "1");
  return apiGet<RawDeskProductInfo>(`/api/markets/product-info?${params}`, {
    ...(signal ? { signal } : {}),
  }).then(toDeskProductInfo);
}

function startSharedProductInfo(
  key: string,
  market: "kr" | "us",
  symbol: string,
  options: ProductInfoOptions,
): ProductInfoSharedRequest {
  const controller = new AbortController();
  let entry!: ProductInfoSharedRequest;
  const request = requestDeskProductInfo(market, symbol, options, controller.signal);
  const promise = request.then((product) => {
    if (!controller.signal.aborted) {
      productInfoCache.set(key, { at: Date.now(), product });
    }
    return product;
  }).finally(() => {
    entry.finished = true;
    if (productInfoInflight.get(key) === entry) productInfoInflight.delete(key);
  });
  entry = { controller, consumers: 0, finished: false, promise };
  productInfoInflight.set(key, entry);
  return entry;
}

function consumeSharedProductInfo(
  key: string,
  entry: ProductInfoSharedRequest,
  signal?: AbortSignal,
): Promise<DeskProductInfo> {
  entry.consumers += 1;
  let released = false;
  const release = () => {
    if (released) return;
    released = true;
    entry.consumers -= 1;
    if (entry.consumers <= 0 && !entry.finished) {
      if (productInfoInflight.get(key) === entry) productInfoInflight.delete(key);
      entry.controller.abort();
    }
  };
  if (!signal) {
    return entry.promise.then(
      (product) => { release(); return product; },
      (error) => { release(); throw error; },
    );
  }
  if (signal.aborted) {
    release();
    return Promise.reject(abortError());
  }
  return new Promise<DeskProductInfo>((resolve, reject) => {
    const onAbort = () => {
      cleanup();
      release();
      reject(abortError());
    };
    const cleanup = () => signal.removeEventListener("abort", onAbort);
    signal.addEventListener("abort", onAbort, { once: true });
    entry.promise.then(
      (product) => {
        if (released) return;
        cleanup();
        release();
        resolve(product);
      },
      (error) => {
        if (released) return;
        cleanup();
        release();
        reject(error);
      },
    );
  });
}

/** `GET /api/markets/product-info` — 국장·미장 공용 단일 상품 정보 조회.
 * 같은 키의 동시 호출은 하나의 in-flight GET을 공유하고 짧게 캐시한다.
 * refresh=true는 항상 새로 조회해 캐시를 갱신한다. */
export async function getDeskProductInfo(
  market: "kr" | "us",
  symbol: string,
  options: ProductInfoOptions = {},
): Promise<DeskProductInfo> {
  if (options.signal?.aborted) throw abortError();
  const key = productInfoKey(market, symbol, options);
  if (options.refresh) {
    const product = await requestDeskProductInfo(market, symbol, options, options.signal);
    if (!options.signal?.aborted) productInfoCache.set(key, { at: Date.now(), product });
    return product;
  }
  const cached = productInfoCache.get(key);
  if (cached && Date.now() - cached.at < PRODUCT_INFO_CACHE_TTL_MS) return cached.product;
  let shared = productInfoInflight.get(key);
  if (!shared || shared.finished) shared = startSharedProductInfo(key, market, symbol, options);
  return consumeSharedProductInfo(key, shared, options.signal);
}
