"use client";

/**
 * 구독 설정(관심종목 추가/삭제) 정식 화면 `/markets/watchlist` — 데이터 계층.
 * (design-preview 프리뷰 판을 승격한 것 — 파일명의 preview 는 이력 보존용.)
 *
 * **실쓰기 화면**이다 — 다만 쓰는 대상은 사용자 구독 설정뿐이고, 게이트웨이
 * 엔드포인트는 아래가 전부다.
 *   조회  GET  /api/markets/watchlists/domestic · /overseas
 *   저장  POST /api/markets/watchlists/domestic · /overseas
 *   검색  GET  /api/symbols/search (국장) · /api/symbols/overseas/search (미장)
 * 주문·계좌 변경 API 는 이 화면에서 한 건도 호출하지 않는다.
 *
 * 저장은 증분이 아니라 **entries 전량 치환**이다(게이트웨이 SyncDomestic/
 * SyncOverseas 가 config 의 해당 시장 목록을 통째로 갈아끼운다). 그래서
 * "현재 목록 ± 1건"을 만들어 POST 하고, 성공 직후 GET 을 다시 돌려
 * 화면을 서버가 정규화한 결과로 맞춘다.
 *
 * 전량 치환이라 **재조회 완료 전까지 다음 편집을 받으면 안 된다**. 기다리지
 * 않으면 두 번째 요청이 "직전 저장이 반영되지 않은 목록"을 base 로 만들어
 * 그대로 서버에 기록하고, 첫 저장이 조용히 취소된다(5건에서 row1 삭제 →
 * 응답 도착 → GET 완료 전 row2 삭제 → row1 부활). 그래서 `commit` 은
 * `await board.refresh()` 까지 끝난 뒤에야 `saving` 을 푼다.
 *
 * 구독목록의 정본은 서버 config 이며 브라우저 캐시는 두지 않는다.
 *
 * 훅은 `useWatchlistPreview` 하나로 묶는다 — 조회/검색/저장 상태가 서로를
 * 물고 있어서 쪼개면 화면이 어긋난다(AGENTS 규약 14).
 */

import { useEffect, useState } from "react";
import { formatKstTimestamp } from "../../../lib/markets/shared/desk-format";
import { useLiveBoard, type LiveBoardState } from "@/lib/boards/live-boards";
import {
  getDomesticTrendWatchlist,
  getOverseasTrendWatchlist,
  syncDomesticTrendWatchlist,
  syncOverseasTrendWatchlist,
} from "@/lib/api/trend-recorder";
import { searchSymbols } from "@/lib/api/symbols";
import { ApiError } from "@/lib/api/client";
import { searchOverseasWatchlistEntries, type OverseasWatchlistSearchResult } from "@/lib/api/overseas-market";
import {
  displayDomesticStockCode,
  normalizeDomesticStockCodeWithPrefix,
} from "@/lib/domestic-stock-code";
import type { WatchlistEntrySeed } from "@/lib/subscribed-stocks";
import { overseasWatchlistKey, type OverseasWatchlistEntry } from "@/lib/overseas-stocks";
// 정규화(중복제거 규칙)는 공통 모듈을 쓴다.
import {
  normalizeOverseasWatchlistEntries as normalizeOverseasEntries,
  normalizeWatchlistEntries as normalizeDomesticEntries,
} from "@/lib/watchlist-normalize";
import type { Symbol } from "@/types/symbols";

/** 국장/미장 탭 — 실서비스 WatchlistSettingsMarketTab 과 같은 값. */
export type WatchlistMarketTab = "domestic" | "overseas";

/** 화면 알림 — 저장 성공/중복 안내/실패 사유. */
export interface WatchlistNotice {
  tone: "ok" | "info" | "error";
  text: string;
}

/** 국장/미장 공통 표시 행 — 표와 필터가 한 경로만 타게 정규화한다. */
export interface WatchRow {
  /** 삭제 키 — 국장은 `A`+6자리 종목코드, 미장은 거래소+티커. */
  key: string;
  /** 표시용 코드 — 국장은 6자리(접두 제거), 미장은 티커. */
  code: string;
  name: string;
  /** 거래소 — 국장 KOSPI/KOSDAQ, 미장 NAS/NYS/AMS. */
  exchange: string;
  /** 미장 섹터. 국장 워치리스트 엔트리에는 없어 null. */
  sector: string | null;
}

interface CandidateView {
  key: string;
  code: string;
  name: string;
  exchange: string;
  sector: string | null;
  /** 이미 구독 중 — 추가 버튼을 막고 이유를 보여준다. */
  already: boolean;
}

/** 검색 결과 후보 — 추가 시 실서비스와 같은 payload 를 그대로 POST 한다. */
export type WatchCandidate =
  | (CandidateView & { market: "domestic"; symbol: Symbol })
  | (CandidateView & { market: "overseas"; entry: OverseasWatchlistEntry });

export interface WatchlistBundle {
  domestic: WatchlistEntrySeed[];
  overseas: OverseasWatchlistEntry[];
  /** 거래소를 인식할 수 없어 화면에서 숨긴 저장 항목의 원값. 저장할 때 그대로 되돌려 보존한다. */
  overseasHidden: unknown[];
  /** 게이트웨이가 이 (user, mode) 조합의 config 파일을 갖고 있는지. */
  domesticConfigured: boolean;
  overseasConfigured: boolean;
}

/** 검색 디바운스 — 구 미장 검색 훅에서 승계한 220ms(과도한 심볼 검색 호출 방지). */
const SEARCH_DEBOUNCE_MS = 220;
/** 국장 검색 건수 — 실서비스 SymbolSearch 와 같은 10건. */
const DOMESTIC_SEARCH_LIMIT = 10;

/**
 * 화면용 오류 문구 — 브라우저(「Failed to fetch」)·게이트웨이 원문(영문 내부 사유)은
 * 그대로 내지 않고 연결 실패/서버 처리 실패/요청 거부만 구분한다.
 */
export function watchlistErrorText(error: unknown): string {
  if (error instanceof ApiError) {
    return error.statusCode >= 500 ? "서버가 처리하지 못했습니다" : "요청이 거부되었습니다";
  }
  if (error instanceof TypeError) {
    return "서버에 연결하지 못했습니다";
  }
  return "서버가 처리하지 못했습니다";
}

export async function loadWatchlists(): Promise<WatchlistBundle> {
  // 실패 사유는 화면에 그대로 나가므로(구독 목록 조회 실패 — …) 사용자 문구로 바꿔 던진다.
  const [domestic, overseas] = await Promise.all([
    getDomesticTrendWatchlist(),
    getOverseasTrendWatchlist(),
  ]).catch((error: unknown) => {
    throw new Error(watchlistErrorText(error));
  });
  if (domestic.status !== "success" || overseas.status !== "success") {
    throw new Error(watchlistErrorText(null));
  }
  return {
    domestic: normalizeDomesticEntries(domestic.data?.entries ?? []),
    overseas: normalizeOverseasEntries(overseas.data?.entries ?? []),
    overseasHidden: (overseas.data?.entries ?? []).filter(
      (entry: unknown) => normalizeOverseasEntries([entry]).length === 0,
    ),
    domesticConfigured: domestic.data?.configured === true,
    overseasConfigured: overseas.data?.configured === true,
  };
}

const EXCHANGE_LABELS: Record<string, string> = {
  NAS: "나스닥", NASDAQ: "나스닥", NYS: "뉴욕", NYSE: "뉴욕", AMS: "아멕스", AMEX: "아멕스",
  KOSPI: "코스피", KOSDAQ: "코스닥", KONEX: "코넥스",
};

/** 거래소 표시 이름 — 내부 약어(NAS·NYS·KOSPI)를 화면에 그대로 내지 않는다(WL-04). */
export function exchangeDisplayName(raw: string | null | undefined): string {
  const code = (raw ?? "").trim();
  return EXCHANGE_LABELS[code.toUpperCase()] ?? code;
}

/** 섹터 표시 — 게이트웨이 내부 표식(「LS VERIFIED TICKER」 등)은 섹터가 아니다(WL-02). 저장값은 건드리지 않는다. */
export function watchlistSectorText(raw: string | null | undefined): string | null {
  const sector = (raw ?? "").trim();
  if (!sector || /^LS (VERIFIED TICKER|FEED)$/i.test(sector)) return null;
  return sector;
}

/** 요청이 끝난 부분 결과와 이전 목록의 실제 기준시각을 표시한다. */
export function overseasSearchNotice(result: { partial?: boolean; stale?: boolean; warning?: string; master_fetched_at?: string } | null): string | null {
  if (!result) return null;
  const asOf = result.master_fetched_at && Number.isFinite(Date.parse(result.master_fetched_at))
    ? formatKstTimestamp(result.master_fetched_at, { date: true }).replace(/ KST$/, "") : null;
  return [
    result.partial ? "일부 결과만 표시" : null,
    result.stale ? `이전 목록${asOf ? ` · 기준 ${asOf}` : ""}` : null,
    !result.partial && result.warning ? "조회 실패 · 일부 결과만 표시" : null,
  ].filter(Boolean).join(" · ") || null;
}

/** partial 응답 뒤 같은 검색어를 다시 조회하기까지의 지연 — 게이트웨이가 늦은 확인 결과를 다음 조회에 싣는다. */
const PARTIAL_RETRY_MS = 1_500;

/**
 * 미장 검색 — 응답이 partial(시간 초과로 일부만)이면 받은 결과를 먼저 보이고, 짧은 지연 뒤
 * 같은 검색어로 **한 번만** 다시 조회해 교체한다. 다시 받은 것도 partial 이면 그대로 둔다(무한 반복 금지).
 * 검색어가 바뀌어 취소된 뒤 도착한 응답은 버린다. 재조회 실패는 먼저 받은 결과를 유지한다.
 */
export async function searchOverseasWithPartialRetry(
  search: () => Promise<OverseasWatchlistSearchResult>,
  onResult: (result: OverseasWatchlistSearchResult) => void,
  isCancelled: () => boolean,
  /** 재조회 예약 — 호출자가 handle 을 보관해 검색어가 바뀌면 지운다. */
  schedule: (run: () => void, ms: number) => void,
): Promise<void> {
  const first = await search();
  if (isCancelled()) return;
  onResult(first);
  if (!first.partial) return;
  schedule(() => {
    void (async () => {
      if (isCancelled()) return;
      try {
        const second = await search();
        if (!isCancelled()) onResult(second);
      } catch {
        // 재조회 실패 — 먼저 받은 결과와 「일부 결과만 표시」를 그대로 둔다.
      }
    })();
  }, PARTIAL_RETRY_MS);
}

export function domesticRow(entry: WatchlistEntrySeed): WatchRow {
  return {
    key: entry.code,
    code: displayDomesticStockCode(entry.code),
    name: entry.name,
    exchange: exchangeDisplayName(entry.exchange_name) || "—",
    sector: null,
  };
}

/** 거래소를 인식할 수 없어 숨겨 두었던 저장 항목 — 「거래소 미확인」 줄로 보여 사용자가 지울 수 있다. */
export function hiddenOverseasRow(raw: unknown, index: number): WatchRow {
  const row = (raw && typeof raw === "object" ? raw : {}) as Record<string, unknown>;
  const symbol = typeof row.symbol === "string" && row.symbol.trim() ? row.symbol.trim().toUpperCase() : "?";
  const name = typeof row.name === "string" && row.name.trim() ? row.name.trim() : symbol;
  return { key: `hidden:${index}`, code: symbol, name, exchange: "거래소를 선택해 주세요", sector: null };
}

export function overseasRow(entry: OverseasWatchlistEntry): WatchRow {
  return {
    key: overseasWatchlistKey(entry),
    code: entry.symbol,
    name: entry.name,
    exchange: exchangeDisplayName(entry.exchange),
    sector: watchlistSectorText(entry.sector),
  };
}

/**
 * 목록 필터 — 실서비스 filterDomesticWatchlist/filterOverseasWatchlist 규칙.
 * 국장은 종목명·6자리 코드, 미장은 종목명·티커·섹터를 본다.
 */
export function filterRows(rows: WatchRow[], filter: string) {
  const keyword = filter.trim().toLowerCase();
  if (!keyword) {
    return rows;
  }
  return rows.filter(
    (row) =>
      row.name.toLowerCase().includes(keyword) ||
      row.code.toLowerCase().includes(keyword) ||
      (row.sector ?? "").toLowerCase().includes(keyword),
  );
}

export interface WatchlistPreviewState {
  board: LiveBoardState<WatchlistBundle>;
  /** GET 이 한 번이라도 성공했는지. false 면 목록을 비워 두고 저장을 막는다. */
  live: boolean;
  tab: WatchlistMarketTab;
  setTab: (next: WatchlistMarketTab) => void;
  rows: WatchRow[];
  configured: boolean;
  filter: string;
  setFilter: (next: string) => void;
  query: string;
  setQuery: (next: string) => void;
  candidates: WatchCandidate[];
  searching: boolean;
  searchError: string | null;
  searchNotice: string | null;
  saving: boolean;
  notice: WatchlistNotice | null;
  addCandidate: (candidate: WatchCandidate) => void;
  removeRow: (row: WatchRow) => void;
}

export function useWatchlistPreview(): WatchlistPreviewState {
  // 구독 설정은 사용자가 저장할 때만 바뀐다 — 주기 폴링 없이 실패 시에만 재시도한다.
  const board = useLiveBoard<WatchlistBundle>({
    load: loadWatchlists,
    retryMs: 20_000,
  });

  const [tab, setTab] = useState<WatchlistMarketTab>("domestic");
  const [filter, setFilter] = useState("");
  const [query, setQuery] = useState("");
  const [candidates, setCandidates] = useState<WatchCandidate[]>([]);
  const [searching, setSearching] = useState(false);
  const [searchError, setSearchError] = useState<string | null>(null);
  const [searchNotice, setSearchNotice] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState<WatchlistNotice | null>(null);

  const live = board.data !== null;
  // 게이트웨이가 죽어 있으면 목록은 비어 있고(고정 샘플을 만들어 보여주지 않는다) 저장은 막는다.
  const domesticEntries: WatchlistEntrySeed[] = board.data?.domestic ?? [];
  const overseasEntries: OverseasWatchlistEntry[] = board.data?.overseas ?? [];

  const rows =
    tab === "domestic"
      ? domesticEntries.map(domesticRow)
      : [
          ...overseasEntries.map(overseasRow),
          ...(board.data?.overseasHidden ?? []).map(hiddenOverseasRow),
        ];
  const configured =
    tab === "domestic"
      ? board.data?.domesticConfigured === true
      : board.data?.overseasConfigured === true;

  const domesticKeys = domesticEntries.map((entry) => entry.code);
  const overseasKeys = overseasEntries.map(overseasWatchlistKey);
  // 중복 판정 키를 문자열로 접어 effect 의존성으로 쓴다(배열은 매 렌더 새 참조).
  const subscribedSignature = (
    tab === "domestic" ? domesticKeys : overseasKeys
  ).join(",");

  useEffect(() => {
    const keyword = query.trim();
    setSearchNotice(null);
    if (!keyword) {
      setCandidates([]);
      setSearchError(null);
      setSearching(false);
      return;
    }

    let cancelled = false;
    let retryHandle: number | undefined;
    setSearching(true);
    const subscribed = new Set(subscribedSignature.split(","));
    const handle = window.setTimeout(async () => {
      try {
        if (tab === "overseas") {
          await searchOverseasWithPartialRetry(
            () => searchOverseasWatchlistEntries(keyword),
            (overseas) => {
              setCandidates([...overseas.entries].sort((a, b) =>
                Number(b.symbol.toUpperCase() === keyword.toUpperCase()) - Number(a.symbol.toUpperCase() === keyword.toUpperCase()) ||
                Number(/(?:ETF|ETN|LEVERAGE|DAILY|INVERSE|[23]X)/i.test(a.name)) - Number(/(?:ETF|ETN|LEVERAGE|DAILY|INVERSE|[23]X)/i.test(b.name))
              ).map((entry) => ({
                market: "overseas",
                entry,
                key: overseasWatchlistKey(entry),
                code: entry.symbol,
                name: entry.name,
                exchange: exchangeDisplayName(entry.exchange),
                sector: watchlistSectorText(entry.sector),
                already: subscribed.has(overseasWatchlistKey(entry)),
              })));
              setSearchNotice(overseasSearchNotice(overseas));
              setSearchError(null);
              setSearching(false);
            },
            () => cancelled,
            (run, ms) => { retryHandle = window.setTimeout(run, ms); },
          );
          return;
        }
        const domestic = await searchSymbols(keyword, DOMESTIC_SEARCH_LIMIT);
        const next: WatchCandidate[] = domestic.items.map((symbol) => {
                const key = normalizeDomesticStockCodeWithPrefix(symbol.code);
                return {
                  market: "domestic",
                  symbol,
                  key,
                  code: displayDomesticStockCode(symbol.code),
                  name: symbol.name,
                  exchange: exchangeDisplayName(symbol.exchange_name) || "—",
                  sector: null,
                  already: subscribed.has(key),
                };
              });
        if (cancelled) {
          return;
        }
        setCandidates(next);
        setSearchNotice(overseasSearchNotice(domestic));
        setSearchError(null);
      } catch (error) {
        if (cancelled) {
          return;
        }
        setCandidates([]);
        setSearchError(watchlistErrorText(error));
      } finally {
        if (!cancelled) {
          setSearching(false);
        }
      }
    }, SEARCH_DEBOUNCE_MS);

    return () => {
      cancelled = true;
      window.clearTimeout(handle);
      if (retryHandle !== undefined) window.clearTimeout(retryHandle);
    };
  }, [query, tab, subscribedSignature]);

  /**
   * 전량 치환 POST → 성공하면 GET 재조회 **완료까지 대기** → 실서비스 캐시 갱신.
   * 실패하면 사유를 그대로 화면에 남긴다.
   *
   * `await board.refresh()` 가 이 함수의 핵심이다 — 재조회 전에 `saving` 을 풀면
   * 다음 편집이 stale base 로 전량 치환 POST 를 만들어 직전 저장을 되돌린다.
   * 캐시는 재조회가 준 **서버 기준값**으로 쓰고, 재조회가 실패/무효화돼 기준값이
   * 없으면 방금 POST 한 payload 로 대신한다(둘 다 remote 와 같은 집합이다).
   */
  const commit = async (
    market: WatchlistMarketTab,
    next: WatchlistEntrySeed[] | OverseasWatchlistEntry[],
    successText: string,
    hiddenOverseas: unknown[] = board.data?.overseasHidden ?? [],
  ) => {
    setSaving(true);
    setNotice(null);
    try {
      const response =
        market === "domestic"
          ? await syncDomesticTrendWatchlist(next as WatchlistEntrySeed[])
          : await syncOverseasTrendWatchlist([
              ...(next as OverseasWatchlistEntry[]),
              ...(hiddenOverseas as OverseasWatchlistEntry[]),
            ]);
      if (response.status !== "success") {
        throw new Error("저장 응답 실패");
      }
      setNotice({ tone: "ok", text: successText });
      // 저장 후 목록 재조회 — 서버가 정규화·정렬한 결과로 화면을 맞춘다.
      await board.refresh();
    } catch (error) {
      setNotice({ tone: "error", text: `저장 실패 — ${watchlistErrorText(error)}` });
    } finally {
      setSaving(false);
    }
  };

  const blockedWhenOffline = () => {
    if (live) {
      return false;
    }
    setNotice({
      tone: "error",
      text: "서버 응답이 없어 저장할 수 없습니다.",
    });
    return true;
  };

  const addCandidate = (candidate: WatchCandidate) => {
    if (saving || blockedWhenOffline()) {
      return;
    }
    if (candidate.market === "domestic") {
      const code = normalizeDomesticStockCodeWithPrefix(candidate.symbol.code);
      if (!code) {
        setNotice({
          tone: "error",
          text: `${candidate.symbol.name} 종목코드를 확인할 수 없습니다.`,
        });
        return;
      }
      if (domesticEntries.some((entry) => entry.code === code)) {
        setNotice({
          tone: "info",
          text: `${candidate.symbol.name}은 이미 구독 목록에 있습니다.`,
        });
        return;
      }
      setQuery("");
      void commit(
        "domestic",
        normalizeDomesticEntries([
          ...domesticEntries,
          {
            code,
            name: candidate.symbol.name,
            exchange: candidate.symbol.exchange,
            exchange_name: candidate.symbol.exchange_name,
          },
        ]),
        `${candidate.symbol.name}을 구독 목록에 추가했습니다.`,
      );
      return;
    }

    const entry = candidate.entry;
    if (overseasEntries.some((item) => overseasWatchlistKey(item) === overseasWatchlistKey(entry))) {
      setNotice({
        tone: "info",
        text: `${entry.name}은 이미 미국 주식 구독 목록에 있습니다.`,
      });
      return;
    }
    setQuery("");
    void commit(
      "overseas",
      normalizeOverseasEntries([...overseasEntries, entry]),
      `${entry.name}을 미국 주식 구독 목록에 추가했습니다.`,
    );
  };

  const removeRow = (row: WatchRow) => {
    if (saving || blockedWhenOffline()) {
      return;
    }
    if (tab === "domestic") {
      void commit(
        "domestic",
        domesticEntries.filter((entry) => entry.code !== row.key),
        `${row.name}을 구독 목록에서 제거했습니다.`,
      );
      return;
    }
    if (row.key.startsWith("hidden:")) {
      const hidden = board.data?.overseasHidden ?? [];
      void commit(
        "overseas",
        overseasEntries,
        `${row.name}을 미국 주식 구독 목록에서 제거했습니다.`,
        hidden.filter((_, index) => `hidden:${index}` !== row.key),
      );
      return;
    }
    void commit(
      "overseas",
      overseasEntries.filter((entry) => overseasWatchlistKey(entry) !== row.key),
      `${row.name}을 미국 주식 구독 목록에서 제거했습니다.`,
    );
  };

  const changeTab = (next: WatchlistMarketTab) => {
    if (next === tab) {
      return;
    }
    setTab(next);
    setFilter("");
    setQuery("");
    setCandidates([]);
    setSearchError(null);
    setSearchNotice(null);
    setNotice(null);
  };

  return {
    board,
    live,
    tab,
    setTab: changeTab,
    rows,
    configured,
    filter,
    setFilter,
    query,
    setQuery,
    candidates,
    searching,
    searchError,
    searchNotice,
    saving,
    notice,
    addCandidate,
    removeRow,
  };
}
