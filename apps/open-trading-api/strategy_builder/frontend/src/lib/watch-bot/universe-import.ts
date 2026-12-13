// 워치봇 작업 일괄 가져오기(WTS #141): 관심종목·BT #82 유니버스(JSON/CSV) 파싱·병합·슬롯 계산.
// 순수 함수만 둔다. 서버(Rust `MAX_WATCH_BOT_STOCKS_PER_JOB`)와 같은 상한을 화면에서도 강제한다.
import type { WatchBotStock } from "@/types/watch-bot";
import {
  realtimeKeyFreeSlots,
  realtimeKeyProvider,
  type RealtimeKeyProvider,
  type RealtimeKeysResponse,
} from "@/lib/api/realtime-keys";

import { watchBotMarketForStocks } from "./runtime-events";

/** 서버 정본 상수(core-engine-rust watch_bot::api::MAX_WATCH_BOT_STOCKS_PER_JOB)와 같다. */
export const MAX_WATCH_BOT_STOCKS_PER_JOB = 50;

/** 실전 계좌는 종목당 체결 1칸 + 호가 1칸을 쓴다. */
export const SLOTS_PER_LIVE_SYMBOL = 2;

export type WatchBotImportMarket = "kr" | "us";

export type UniverseParseResult =
  | { ok: true; market: WatchBotImportMarket | null; name: string | null; stocks: WatchBotStock[] }
  | { ok: false; error: string };

const SNAPSHOT_KEYS = new Set([
  "schema_version", "id", "name", "market", "kind", "created_at", "as_of", "description", "source", "symbols",
]);
const SYMBOL_KEYS = new Set(["code", "name", "exchange", "exchange_name"]);
const ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const AS_OF_PATTERN = /^[0-9]{4}-[0-9]{2}-[0-9]{2}$/;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function symbolToStock(row: Record<string, unknown>): WatchBotStock {
  const code = String(row.code).trim().toUpperCase();
  const stock: WatchBotStock = {
    code,
    name: typeof row.name === "string" && row.name.trim() ? row.name.trim() : code,
  };
  if (typeof row.exchange === "string" && row.exchange.trim()) stock.exchange = row.exchange.trim().toLowerCase();
  if (typeof row.exchange_name === "string" && row.exchange_name.trim()) stock.exchange_name = row.exchange_name.trim();
  return stock;
}

/** `contracts/universe/universe-snapshot.schema.json` 형식 JSON 검증·변환. */
export function parseUniverseSnapshotJson(text: string): UniverseParseResult {
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    return { ok: false, error: "JSON 형식이 올바르지 않습니다." };
  }
  if (!isRecord(data)) return { ok: false, error: "유니버스 스냅샷은 JSON 객체여야 합니다." };
  for (const key of Object.keys(data)) {
    if (!SNAPSHOT_KEYS.has(key)) return { ok: false, error: `스키마에 없는 항목입니다: ${key}` };
  }
  if (data.schema_version !== "1.0") return { ok: false, error: "schema_version 이 1.0 이어야 합니다." };
  if (typeof data.id !== "string" || !ID_PATTERN.test(data.id)) return { ok: false, error: "id 형식이 올바르지 않습니다." };
  if (typeof data.name !== "string" || !data.name || data.name.length > 120) {
    return { ok: false, error: "name 은 1~120자 문자열이어야 합니다." };
  }
  if (data.market !== "kr" && data.market !== "us") return { ok: false, error: "market 은 kr 또는 us 여야 합니다." };
  if (data.kind !== "static_pit" && data.kind !== "current_snapshot") {
    return { ok: false, error: "kind 는 static_pit 또는 current_snapshot 이어야 합니다." };
  }
  if (typeof data.created_at !== "string" || !data.created_at) return { ok: false, error: "created_at 이 필요합니다." };
  if (data.as_of != null && (typeof data.as_of !== "string" || !AS_OF_PATTERN.test(data.as_of))) {
    return { ok: false, error: "as_of 는 YYYY-MM-DD 형식이어야 합니다." };
  }
  if (!Array.isArray(data.symbols) || data.symbols.length === 0) {
    return { ok: false, error: "symbols 에 종목이 1개 이상 있어야 합니다." };
  }
  const stocks: WatchBotStock[] = [];
  for (const [index, raw] of data.symbols.entries()) {
    if (!isRecord(raw)) return { ok: false, error: `symbols[${index}] 가 객체가 아닙니다.` };
    for (const key of Object.keys(raw)) {
      if (!SYMBOL_KEYS.has(key)) return { ok: false, error: `symbols[${index}] 에 스키마에 없는 항목이 있습니다: ${key}` };
    }
    if (typeof raw.code !== "string" || !raw.code.trim() || raw.code.length > 32) {
      return { ok: false, error: `symbols[${index}].code 는 1~32자 문자열이어야 합니다.` };
    }
    stocks.push(symbolToStock(raw));
  }
  return { ok: true, market: data.market, name: data.name, stocks };
}

/** `code,name,exchange` CSV(머리글 선택). */
export function parseUniverseCsv(text: string): UniverseParseResult {
  const lines = text.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
  if (lines.length === 0) return { ok: false, error: "CSV 에 종목이 없습니다." };
  const cells = (line: string) => line.split(",").map((cell) => cell.trim().replace(/^"|"$/g, ""));
  let rows = lines.map(cells);
  if (rows[0][0].toLowerCase() === "code") rows = rows.slice(1);
  if (rows.length === 0) return { ok: false, error: "CSV 에 종목이 없습니다." };
  const stocks: WatchBotStock[] = [];
  for (const [index, row] of rows.entries()) {
    if (!row[0] || row[0].length > 32) return { ok: false, error: `${index + 1}번째 줄의 종목 코드가 비었거나 너무 깁니다.` };
    stocks.push(symbolToStock({ code: row[0], name: row[1] ?? "", exchange: row[2] ?? "" }));
  }
  return { ok: true, market: null, name: null, stocks };
}

export function parseUniverseInput(text: string): UniverseParseResult {
  const trimmed = text.trim();
  if (!trimmed) return { ok: false, error: "가져올 내용이 비어 있습니다." };
  return trimmed.startsWith("{") ? parseUniverseSnapshotJson(trimmed) : parseUniverseCsv(trimmed);
}

export interface ImportMergeResult {
  /** 병합 결과. 거부되면 현재 목록 그대로다(조용히 자르지 않는다). */
  stocks: WatchBotStock[];
  applied: boolean;
  added: number;
  duplicates: number;
  /** 작업 시장과 달라 제외한 종목 수(관심종목처럼 여러 시장이 섞인 입력). */
  skippedOtherMarket: number;
  error: string | null;
}

/**
 * 가져온 종목을 현재 작업에 병합한다. 시장 혼합·상한 초과는 거부하고 사유를 돌려준다.
 * `declaredMarket` 이 있으면(스냅샷 market) 그 시장만 허용, 관심종목처럼 없으면 작업 시장으로 거른다.
 */
export function mergeImportedStocks(
  current: readonly WatchBotStock[],
  incoming: readonly WatchBotStock[],
  options: { declaredMarket?: WatchBotImportMarket | null; filterMarket?: WatchBotImportMarket | null } = {},
): ImportMergeResult {
  const reject = (error: string): ImportMergeResult => ({
    stocks: [...current], applied: false, added: 0, duplicates: 0, skippedOtherMarket: 0, error,
  });
  const currentMarket = watchBotMarketForStocks(current);
  if (currentMarket === "mixed") return reject("현재 작업에 국장과 미장 종목이 섞여 있습니다. 먼저 한 시장으로 정리해 주세요.");
  const target: WatchBotImportMarket | null =
    currentMarket === "kr" || currentMarket === "us" ? currentMarket : options.declaredMarket ?? options.filterMarket ?? null;
  if (options.declaredMarket && target && options.declaredMarket !== target) {
    return reject(`유니버스 시장(${label(options.declaredMarket)})이 작업 시장(${label(target)})과 달라 가져올 수 없습니다.`);
  }
  let skipped = 0;
  let pool: WatchBotStock[] = [...incoming];
  if (!options.declaredMarket && target) {
    pool = incoming.filter((stock) => {
      const market = watchBotMarketForStocks([stock]);
      const keep = market === target;
      if (!keep) skipped += 1;
      return keep;
    });
  } else if (options.declaredMarket) {
    const wrong = incoming.find((stock) => {
      const market = watchBotMarketForStocks([stock]);
      return market !== "unknown" && market !== options.declaredMarket;
    });
    if (wrong) return reject(`${wrong.code} 종목이 유니버스 시장(${label(options.declaredMarket)})과 맞지 않습니다.`);
  }
  const seen = new Set(current.map((stock) => stock.code.trim().toUpperCase()));
  const fresh: WatchBotStock[] = [];
  let duplicates = 0;
  for (const stock of pool) {
    const key = stock.code.trim().toUpperCase();
    if (seen.has(key)) {
      duplicates += 1;
      continue;
    }
    seen.add(key);
    fresh.push(stock);
  }
  if (watchBotMarketForStocks([...current, ...fresh]) === "mixed") {
    return { ...reject("국장과 미장 종목이 섞여 있어 가져올 수 없습니다."), duplicates, skippedOtherMarket: skipped };
  }
  const total = current.length + fresh.length;
  if (total > MAX_WATCH_BOT_STOCKS_PER_JOB) {
    return {
      ...reject(
        `작업당 최대 ${MAX_WATCH_BOT_STOCKS_PER_JOB}종목까지 넣을 수 있습니다. 가져오면 ${total}종목이 되어 ${total - MAX_WATCH_BOT_STOCKS_PER_JOB}종목 초과라 가져오지 않았습니다.`,
      ),
      duplicates,
      skippedOtherMarket: skipped,
    };
  }
  return { stocks: [...current, ...fresh], applied: true, added: fresh.length, duplicates, skippedOtherMarket: skipped, error: null };
}

function label(market: WatchBotImportMarket) {
  return market === "kr" ? "국장" : "미장";
}

export interface ProviderSlotUsage {
  provider: RealtimeKeyProvider;
  /** 남은 구독 칸 합계(활성·오류 없는 키). */
  freeSlots: number;
  keys: number;
}

export interface SlotAdvice {
  selected: number;
  max: number;
  overCap: boolean;
  providers: ProviderSlotUsage[];
  /** 선택 종목 수가 여유 칸보다 많은 증권사 경고. */
  warnings: string[];
}

/** 실시간 키 현황으로 증권사별 남은 구독 칸을 구해 선택 종목 수와 비교한다(실전 종목당 체결+호가 2칸 기준). */
export function computeSlotAdvice(
  response: RealtimeKeysResponse | null,
  selected: number,
  market: WatchBotImportMarket | null,
): SlotAdvice {
  const keys = response?.keys ?? [];
  const providers: ProviderSlotUsage[] = [];
  for (const provider of ["ls", "kis"] as const) {
    const usable = keys.filter((key) => realtimeKeyProvider(key) === provider && key.active && !key.error && key.session_limit > 0);
    if (usable.length === 0) continue;
    const freeSlots = usable.reduce((sum, key) => sum + Math.max(0, realtimeKeyFreeSlots(keys, key, response?.assignments)), 0);
    providers.push({ provider, freeSlots, keys: usable.length });
  }
  const warnings: string[] = [];
  const neededSlots = selected * SLOTS_PER_LIVE_SYMBOL;
  for (const usage of providers) {
    if (market === "us" && usage.provider === "kis") continue; // 한투는 미장 시세를 구독하지 않는다.
    if (neededSlots > usage.freeSlots) {
      warnings.push(
        `${usage.provider === "ls" ? "LS" : "한투"} 실시간 구독 여유 ${usage.freeSlots}칸보다 실전 필요 칸(선택 ${selected}종목 × ${SLOTS_PER_LIVE_SYMBOL} = ${neededSlots}칸)이 많아 일부는 실시간이 아닐 수 있습니다.`,
      );
    }
  }
  return { selected, max: MAX_WATCH_BOT_STOCKS_PER_JOB, overCap: selected > MAX_WATCH_BOT_STOCKS_PER_JOB, providers, warnings };
}
