/**
 * 데스크 상품군 판정 단일 원천 — 순수 TypeScript, `"use client"` 금지.
 *
 * Server Component(`app/markets/page.tsx`), 공용 훅(`useDeskController`),
 * 라이브 훅(`useDeskLiveData`), 데스크톱·모바일 컴포넌트가 **모두 이 모듈에서**
 * 상품군 판정을 가져온다. 여기서 시장(kr/us) 분기를 만들지 않는다 — 국장·미장
 * 공용 1경로를 유지한다.
 */

import type { DeskProductType } from "@/lib/api/product-info";
import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";

/** URL ?code=/?symbol= 에서 초기 종목을 읽는다 — code 우선, symbol 호환. */
export function resolveDeskQueryCode(query: {
  code?: string | string[];
  symbol?: string | string[];
}): string {
  const pick = (value?: string | string[]): string => {
    if (typeof value === "string") return value.trim();
    if (Array.isArray(value)) return value.find((item): item is string => typeof item === "string" && item.trim() !== "")?.trim() ?? "";
    return "";
  };
  return pick(query.code) || pick(query.symbol);
}

/** `KR` 12자리 채권 표준코드 */
const KR_BOND_CODE = /^KR[0-9A-Z]{10}$/;
/** 국내 선물·옵션 6~9자리 영숫자(명시 상품군일 때) */
const DOMESTIC_FO_ANY = /^[0-9A-Z]{6,9}$/;
/** 명시 상품군이 없을 때 안전하게 파생코드로 인정하는 8~9자리 영숫자 */
const DOMESTIC_FO_DERIVED = /^[0-9A-Z]{8,9}$/;

const NON_STOCK_PRODUCTS: ReadonlySet<DeskProductType> = new Set([
  "etf",
  "etn",
  "domestic_bond",
  "domestic_fo",
  "elw",
  "overseas_fo",
]);

const READ_ONLY_PRODUCTS: ReadonlySet<DeskProductType> = new Set([
  "domestic_bond",
  "domestic_fo",
  "elw",
  "overseas_fo",
]);

const EXPLICIT_PRODUCTS: ReadonlySet<DeskProductType> = new Set([
  "stock",
  "etf",
  "etn",
  "domestic_bond",
  "domestic_fo",
  "elw",
  "overseas_fo",
]);

function asExplicitProductType(value?: string | null): DeskProductType | undefined {
  if (typeof value !== "string") return undefined;
  const normalized = value.trim();
  return EXPLICIT_PRODUCTS.has(normalized as DeskProductType)
    ? (normalized as DeskProductType)
    : undefined;
}

/**
 * 주식 외 상품(ETF·ETN·채권·선옵·ELW·해외선옵)인가 — 주식 전용 섹션 숨김 판정.
 * `productInfo` 가 없거나 `stock` 이면 주식 화면 그대로다.
 */
export function isNonStockProductInfo(
  info?: { productType?: DeskProductType | null } | null,
): boolean {
  const productType = info?.productType;
  return Boolean(productType && NON_STOCK_PRODUCTS.has(productType));
}

/** 데스크 신규 주문을 지원하지 않고 조회 전용인 상품군인가. */
export function isReadOnlyDeskProduct(productType?: DeskProductType | null): boolean {
  return Boolean(productType && READ_ONLY_PRODUCTS.has(productType));
}

/**
 * 국장 종목코드 정규화 — 채권 표준코드·선옵 단축/표준코드·기존 6자리 주식/ETF/ETN.
 *
 * `src/lib/domestic-stock-code.ts` 의 `normalizeDomesticStockCode`(6자리 전용)는
 * 불변으로 두고, 그 위에 2단계 상품군 코드만 확장한다.
 */
export function normalizeDeskDomesticSymbol(
  code?: string | null,
  productType?: DeskProductType | null,
): string {
  if (typeof code !== "string") return "";
  const trimmed = code.trim();
  if (!/^[0-9A-Za-z]+$/.test(trimmed)) return "";
  const upper = trimmed.toUpperCase();

  if (KR_BOND_CODE.test(upper)) return upper;

  if (productType === "elw") {
    // ELW 단축코드는 6자리 영숫자(`57JBHH`)이며 영문이 섞여도 주식 정규화로 흘리지 않는다.
    if (/^[0-9A-Z]{6}$/.test(upper)) return upper;
  }

  if (productType === "domestic_fo") {
    // 명시 선옵이면 6~9자리 모두 허용(`101W09`/`A01609`/`A0169000`/`201W09440`).
    if (DOMESTIC_FO_ANY.test(upper) && !KR_BOND_CODE.test(upper)) return upper;
  } else if (DOMESTIC_FO_DERIVED.test(upper) && !upper.startsWith("KR")) {
    // 상품군 미지정이면 기존 6자리 주식과 충돌하지 않도록 8~9자리만 파생코드로 인정.
    return upper;
  }

  return normalizeDomesticStockCode(trimmed);
}

/**
 * URL 직접 진입 시 첫 프레임에 상품군을 확정한다.
 * 명시 `explicit` 우선, 없으면 코드 패턴으로 보수적으로 추론한다.
 */
export function inferDomesticDeskProductType(
  code?: string | null,
  explicit?: string | null,
): DeskProductType | undefined {
  const declared = asExplicitProductType(explicit);
  if (declared) return declared;
  if (typeof code !== "string") return undefined;
  const upper = code.trim().toUpperCase();
  if (!upper) return undefined;
  if (KR_BOND_CODE.test(upper)) return "domestic_bond";
  if (DOMESTIC_FO_DERIVED.test(upper) && !upper.startsWith("KR")) return "domestic_fo";
  return undefined;
}

/**
 * 시장별 상품군 추론 진입점 — 명시값이 우선이고, 코드 패턴 추론은 국장(`kr`)에서만 한다.
 * 미장(`us`)은 8~9자리 영숫자(`NQZ26`·`6EZ26`)를 국내 파생코드로 오인하지 않도록 추론하지 않고
 * `undefined` 를 돌려 주문 패널이 첫 프레임부터 「확인 중」으로 잠기게 한다.
 */
export function inferDeskProductType(
  market: string,
  code?: string | null,
  explicit?: string | null,
): DeskProductType | undefined {
  const declared = asExplicitProductType(explicit);
  if (declared) return declared;
  return market === "kr" ? inferDomesticDeskProductType(code) : undefined;
}

/** Shared landing initialization for the KR/US desk route wrappers. */
export function resolveDeskLandingProduct(
  market: "kr" | "us",
  code: string,
  productTypeQuery: string,
): { initialCode: string; initialProductType: DeskProductType | undefined } {
  if (market === "kr") {
    const initialProductType = inferDomesticDeskProductType(code, productTypeQuery);
    return { initialProductType, initialCode: normalizeDeskDomesticSymbol(code, initialProductType) };
  }
  const initialProductType = inferDeskProductType("us", code, productTypeQuery);
  return { initialProductType, initialCode: normalizeDeskOverseasSymbol(code, initialProductType) };
}

/** 미장 종목코드 정규화 — 주식(`AAPL`·`BRK.B`)과 해외선물(`6EZ26`·`CUSN23`) 모두 대문자 영숫자·`.`·`-` 1~16자. */
const OVERSEAS_SYMBOL = /^[0-9A-Z][0-9A-Z.-]{0,15}$/;
export function normalizeDeskOverseasSymbol(
  code?: string | null,
  _productType?: DeskProductType | null,
): string {
  if (typeof code !== "string") return "";
  const upper = code.trim().toUpperCase();
  return OVERSEAS_SYMBOL.test(upper) ? upper : "";
}

/**
 * 주문 패널 잠금 해제용 상품군 확정 — 명시값·코드 추론이 없으면 현재 (시장, 종목)과 일치하는
 * `product-info` 응답의 상품군(주식·ETF·ETN·ELW·채권·선옵 모두)을 쓴다.
 * 아직 판정되지 않았으면 `undefined` — 호출자는 주문 패널을 「확인 중」으로 잠가야 한다.
 */
export function resolveConfirmedDeskProductType(
  market: string,
  selected: string,
  explicitProductType: DeskProductType | undefined,
  productInfo?: {
    market: string;
    symbol: string;
    productType?: DeskProductType | null;
  } | null,
): DeskProductType | undefined {
  const known = inferDeskProductType(market, selected, explicitProductType);
  if (known) return known;
  if (!productInfo || !productInfo.productType) return undefined;
  if (productInfo.market !== market) return undefined;
  if (productInfo.symbol.trim().toUpperCase() !== selected.trim().toUpperCase()) return undefined;
  return productInfo.productType;
}

/**
 * `product-info` 응답으로 발견한 조회 전용 상품군 — URL 에 `product_type` 이 없어도
 * 서버 판정(`readOnly`·`orderSupported=false`)을 따라 화면을 조회 전용으로 전환한다.
 * 현재 선택 종목·시장과 일치하는 응답만 인정해 이전 종목 응답의 늦은 도착을 막는다.
 */
export function resolveDiscoveredReadOnlyProductType(
  market: string,
  selected: string,
  productInfo?: {
    market: string;
    symbol: string;
    productType?: DeskProductType | null;
    orderSupported?: boolean | null;
  } | null,
): DeskProductType | undefined {
  if (!productInfo || !productInfo.productType) return undefined;
  if (productInfo.market !== market) return undefined;
  if (productInfo.symbol.trim().toUpperCase() !== selected.trim().toUpperCase()) return undefined;
  if (isReadOnlyDeskProduct(productInfo.productType) || productInfo.orderSupported === false) {
    return productInfo.productType;
  }
  return undefined;
}
