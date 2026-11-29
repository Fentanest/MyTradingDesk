import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
/**
 * context-service 패널 공용 로더 — **국장/미장 공용 1개.**
 *
 * `live/financials.ts` 가 세운 선례("소스는 시장마다 다르지만 context-service 가
 * 같은 봉투로 내보내므로 매퍼는 하나")를 나머지 패널(headlines / community /
 * company-overview / official / reports)까지 확장한 것이다. 시장 분기는
 * `market` 파라미터 하나뿐이다.
 *
 * ── 이 파일이 존재하는 이유 4가지 ───────────────────────────────────────
 * 1. **중복 호출 제거.** `financials` 패널은 재무 도메인과 기업정보 도메인이
 *    같이 쓴다. 요청 단위 프라미스 캐시를 두어 두 도메인이 동시에 돌아도 HTTP
 *    는 1회다(CLAUDE.md 규칙 7). 캐시 키에 종목이 들어 있으므로 종목이 바뀌면
 *    이전 종목 응답이 재사용되는 일은 없다. 공유하는 만큼 **취소 소유권도
 *    공유**해야 해서 캐시 엔트리가 자기 `AbortController` 를 갖고, 호출자
 *    signal 은 refcount 로만 센다(`attachWaiter`).
 * 1-b. **동시 요청 상한.** 이 파일이 데스크의 유일한 context 관문이라, 오리진당
 *    HTTP/1.1 커넥션 6개를 패널 팬아웃이 다 먹고 시세·호가 폴을 막지 않도록
 *    여기서 동시 2건으로 조인다(`PANEL_MAX_INFLIGHT` 주석에 산식).
 * 2. **미러 필드 통일.** 패널 응답은 `meta.*_entries` 를 최상위에도 그대로
 *    미러링한다(context-service `app.py:77-86` TYPED_PANEL_META_KEYS +
 *    `app.py:705-709`). 실측(kr/000660 community)에서 `meta.community_entries`
 *    와 최상위 `community_entries` 는 같은 배열이다. 읽는 쪽이 매번 고민하지
 *    않도록 `panelEntries()` 하나로 통일한다.
 * 3. **정직한 신선도 표기.** context-service DB 캐시는 `cache_ttl_seconds`
 *    (전 패널 900초)를 **무시하고** 오래된 payload 를 `status:"ok"` 로 돌려줄
 *    수 있다. 그래서 "ok" 를 신선함의 근거로 쓰면 안 되고, 유일한 근거는
 *    `last_refresh_at` 이다 — `panelNotes()` 가 이걸 사람이 읽는 사유로 바꾼다.
 *    (사유는 도메인 상태 칩 title 로 나간다. 목업으로 메우지 않는다.)
 */

import {
  getContextPanel,
  type ContextPanelMeta,
  type ContextPanelResponse,
} from "@/lib/api/context";
import { STOCK_INFO_HTTP_TIMEOUT_MS, withDeskRequestTimeout, waitForDeskRequest } from "./request-timeout";
import { registerWebSessionCache } from "@/lib/api/web-session";

export type ContextMarket = "kr" | "us";

export type ContextPanelName =
  | "company-overview"
  | "financials"
  | "reports"
  | "official"
  | "headlines"
  | "community";

/** 패널 한글 라벨 — 상태 사유 문자열에 그대로 들어간다. */
export const CONTEXT_PANEL_LABELS: Record<ContextPanelName, string> = {
  "company-overview": "기업개요",
  financials: "재무",
  reports: "증권사 리포트",
  official: "공시",
  headlines: "뉴스",
  community: "커뮤니티",
};

/**
 * 클라이언트 프라미스 캐시 TTL(ms).
 *
 * 서버 캐시가 이미 900초라 이 값은 "폴링을 이기기 위한 캐시"가 아니라
 * **같은 순간에 여러 도메인이 같은 패널을 부르는 것을 합치기 위한** 창이다.
 *  - financials: 공시 재무는 세션 중 바뀌지 않는다. 재무 도메인(종목 변경 시
 *    1회)과 기업정보 도메인(15분 폴)이 이 창 안에서 응답을 공유한다.
 *  - company-overview/official/reports: 기업정보 도메인 한 번에 3개가 같이
 *    나가고 폴 주기가 15분이라 창을 10분으로 둔다(폴은 항상 미스 → 실제 갱신).
 *  - headlines/community: 소비자가 하나뿐이라 캐시 없음(0) — 폴 주기가 곧
 *    갱신 주기다.
 */
const PANEL_TTL_MS: Record<ContextPanelName, number> = {
  "company-overview": 600_000,
  official: 600_000,
  reports: 600_000,
  financials: 1_800_000,
  headlines: 0,
  community: 0,
};

type CacheEntry = {
  at: number;
  promise: Promise<ContextPanelResponse>;
  /**
   * 이 **요청**의 수명. 호출자의 signal 을 그대로 쓰지 않는 이유가 여기 있다 —
   * 캐시를 공유하는 소비자가 여럿인데 첫 호출자의 signal 에 묶으면 그 하나가
   * 정리될 때 나머지도 같이 죽는다(아래 `attachWaiter` 주석).
   */
  controller: AbortController;
  /** 아직 이 응답을 기다리는 소비자 수. 0 이 되는 순간에만 실제로 끊는다. */
  waiters: number;
  /** 응답이 이미 확정됐는지. 확정 뒤에는 취소 계산을 할 필요가 없다. */
  settled: boolean;
};

/**
 * 캐시는 **최대 12개**만 들고 있는다(패널 6종 × 종목 2개 남짓). 종목을 계속
 * 바꾸며 돌아다녀도 무한히 자라지 않게 가장 오래된 항목부터 버린다.
 */
const PANEL_CACHE_MAX = 12;
const panelCache = new Map<string, CacheEntry>();
registerWebSessionCache(() => panelCache.clear());

/* ── 동시 요청 상한 ────────────────────────────────────────────────────── */

/**
 * **전송 계층 제약**이라 React 계층에서는 보이지 않는 문제다.
 *
 * 데스크는 종목을 열 때 context 패널 6개를 한꺼번에 부른다 —
 * `stock-info.ts` 의 `Promise.allSettled` 4건(company-overview / official /
 * reports / financials) + 뉴스 1 + 커뮤니티 1. 캐시가 없는 종목에서는 이 여섯이
 * 전부 느리다(실측 2026-08-04, 012450: 7.22s / 12.19s / 6.73s / 7.10s /
 * 11.92s / 6.78s).
 *
 * 그런데 이 요청들은 시세·호가·차트 폴과 **같은 오리진**을 쓴다. 게이트웨이는
 * `apps/web-gateway/nginx.conf:25` 의 `listen 8080;` — TLS 가 없으니 h2 도 없고
 * HTTP/1.1 이다. 브라우저의 오리진당 커넥션 상한은 6이고, 그중 3개는
 * `useDeskLiveData` 의 EventSource 3개(시세 `openQuoteStream` / 호가
 * `openOrderbookStream` / 수급 `openFlowStream`)가 **상주 점유**한다. 남는 건
 * 3개뿐이라, 패널 6개를 동시에 던지면 quote/orderbook/candles 폴이 앞선 요청
 * 뒤에 줄을 서서 최대 12초까지 밀린다(head-of-line 블로킹).
 *
 * 그래서 이 파일이 유일한 관문인 점을 이용해 **동시 2건**으로 제한한다.
 *   · 3(SSE) + 2(패널) = 5 → 시세·호가·차트 폴에 항상 최소 1슬롯이 남는다.
 *   · 3으로 올리면 6을 꽉 채워 폴이 0슬롯이 되고, 1로 내리면 콜드 종목에서
 *     여섯 패널이 직렬로 52초가 걸린다.
 * 상한을 넘긴 요청은 FIFO 로 기다리고, **기다리는 동안 취소된 요청은 소켓을
 * 잡지 않고 그대로 버린다**(아래 `requestPanel`).
 */
const PANEL_MAX_INFLIGHT = 2;
let panelInflight = 0;
const panelQueue: (() => void)[] = [];

function acquirePanelSlot(): Promise<void> {
  if (panelInflight < PANEL_MAX_INFLIGHT) {
    panelInflight += 1;
    return Promise.resolve();
  }
  return new Promise<void>((resolve) => {
    panelQueue.push(resolve);
  });
}

function releasePanelSlot() {
  const next = panelQueue.shift();
  // 대기자가 있으면 슬롯을 **그대로 넘긴다**(카운터는 유지) — 내렸다 올리면
  // 그 사이에 끼어든 신규 호출이 상한을 넘길 수 있다.
  if (next) next();
  else panelInflight -= 1;
}

/** 취소 사유 — `AbortError` 이름을 맞춰 호출자가 일반 실패와 구분할 수 있게 한다. */
function abortError(): Error {
  return Object.assign(new Error("요청이 취소되었습니다"), { name: "AbortError" });
}

async function requestPanel(params: {
  market: ContextMarket;
  ticker: string;
  analysisDate: string;
  panel: ContextPanelName;
  signal?: AbortSignal;
}): Promise<ContextPanelResponse> {
  await acquirePanelSlot();
  try {
    // 큐에서 기다리는 동안 종목이 바뀌었을 수 있다 — 그때는 커넥션을 잡지 않는다.
    if (params.signal?.aborted) throw abortError();
    const panel = await withDeskRequestTimeout(params.signal, (requestSignal) =>
      getContextPanel({ ...params, signal: requestSignal }),
      STOCK_INFO_HTTP_TIMEOUT_MS,
    );
    if (params.signal?.aborted) throw abortError();
    const normalize = (value: string) => params.market === "kr"
      ? normalizeDomesticStockCode(value.replace(/\.(KS|KQ)$/i, ""))
      : value.toUpperCase();
    const ticker = panel.ticker || panel.meta?.company_profile?.ticker || panel.company_profile?.ticker;
    const reportedCode = ticker ? normalize(ticker) : null;
    if ((panel.market && panel.market !== params.market) ||
        (reportedCode !== null && (!reportedCode || reportedCode !== normalize(params.ticker)))) {
      throw new Error("선택 종목과 다른 자료가 도착했습니다. 다시 조회해 주세요.");
    }
    return panel;
  } finally {
    releasePanelSlot();
  }
}

/** 오늘(로컬) `YYYY-MM-DD`. `analysis_date` 는 빠지면 422, 빈 값이면 stale 폴백이라 항상 채운다. */
export function contextAnalysisDate(): string {
  const d = new Date();
  const mm = String(d.getMonth() + 1).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  return `${d.getFullYear()}-${mm}-${dd}`;
}

function pruneCache() {
  while (panelCache.size > PANEL_CACHE_MAX) {
    const oldest = panelCache.keys().next();
    if (oldest.done) return;
    panelCache.delete(oldest.value);
  }
}

/**
 * 캐시 엔트리에 소비자 하나를 붙인다 — **취소 소유권을 refcount 로 옮기는 곳.**
 *
 * 예전에는 캐시가 "첫 호출자의 signal 에 묶인" 프라미스를 그대로 재사용했다.
 * 그러면 캐시를 함께 쓰는 다른 도메인이 **남의 취소를 뒤집어쓴다**:
 *  - `financials` 패널은 재무 도메인(`financials.ts`)과 기업정보 도메인
 *    (`stock-info.ts`)이 같이 쓰는데, `useDeskLiveData` 의 effect 선언 순서상
 *    `stockInfo` 가 먼저라 재무는 늘 stockInfo 컨트롤러가 달린 프라미스를 기다렸다.
 *  - React StrictMode(dev)는 mount → cleanup → remount 를 **동기로** 돌린다.
 *    cleanup 의 `controller.abort()` 로 거절된 프라미스가 캐시에서 지워지기 전
 *    (제거는 마이크로태스크) remount 가 그걸 그대로 받아 `allSettled` 4건이 전부
 *    AbortError → `filled === 0` → 기업정보/재무가 **마운트 즉시 영구 실패**했다
 *    (재무는 폴 주기가 없어 종목을 바꾸기 전까지 재시도조차 없다).
 *
 * 이제 요청은 엔트리 자신의 `controller` 로 나가고, 호출자 signal 은 "이 소비자가
 * 아직 기다리는가"만 센다. **마지막 소비자가 떠날 때만** 실제로 끊으므로
 * `useDeskLiveData` 가 노린 "버릴 응답을 네트워크에서도 끊는다"는 그대로 유지된다.
 */
function attachWaiter(
  key: string,
  entry: CacheEntry,
  signal?: AbortSignal,
): Promise<ContextPanelResponse> {
  if (signal?.aborted) return Promise.reject(abortError());
  if (!signal) return entry.promise;
  if (entry.settled) return waitForDeskRequest(entry.promise, signal);
  entry.waiters += 1;
  const onAbort = () => {
    entry.waiters -= 1;
    if (entry.waiters > 0 || entry.settled) return;
    // 이 엔트리를 기다리는 소비자가 하나도 남지 않았다 — 그때 비로소 끊는다.
    // 캐시에서도 먼저 뺀다(끊긴 프라미스를 다음 호출자에게 주지 않는다).
    if (panelCache.get(key) === entry) panelCache.delete(key);
    entry.controller.abort();
  };
  signal.addEventListener("abort", onAbort, { once: true });
  const detach = () => signal.removeEventListener("abort", onAbort);
  entry.promise.then(detach, detach);
  return waitForDeskRequest(entry.promise, signal);
}

/**
 * 패널 1개 조회 — TTL 안이면 진행 중/직전 프라미스를 그대로 돌려준다.
 *
 * 호출자의 `signal` 은 **요청 수명이 아니라 이 소비자의 관심 표명**이다
 * (`attachWaiter`). 요청 자체는 캐시 엔트리가 가진 컨트롤러로 나가고, 캐시를
 * 공유하는 소비자가 전부 떠날 때만 끊긴다. 실패/취소한 프라미스는 캐시에서 즉시
 * 버려 다음 회차가 새로 조회하게 한다.
 */
export function loadContextPanel(
  market: ContextMarket,
  ticker: string,
  panel: ContextPanelName,
  signal?: AbortSignal,
): Promise<ContextPanelResponse> {
  const analysisDate = contextAnalysisDate();
  const key = `${market}|${ticker}|${panel}|${analysisDate}`;
  const ttl = PANEL_TTL_MS[panel];

  // 캐시를 쓰지 않는 패널(headlines/community)은 소비자가 하나뿐이라 호출자
  // signal 을 그대로 쓴다 — 취소를 뒤집어쓸 상대가 없다.
  if (ttl <= 0) return requestPanel({ market, ticker, analysisDate, panel, signal });

  const hit = panelCache.get(key);
  // `controller.signal.aborted` 를 **동기로** 확인한다. 거절된 프라미스를 캐시에서
  // 지우는 건 마이크로태스크라 StrictMode 의 cleanup→remount 사이에는 아직 남아
  // 있고, 그 죽은 프라미스를 재사용하면 remount 가 즉시 실패한다.
  if (hit && !hit.controller.signal.aborted && Date.now() - hit.at < ttl) {
    return attachWaiter(key, hit, signal);
  }

  const controller = new AbortController();
  const entry: CacheEntry = {
    at: Date.now(),
    controller,
    waiters: 0,
    settled: false,
    promise: requestPanel({ market, ticker, analysisDate, panel, signal: controller.signal }),
  };
  panelCache.set(key, entry);
  pruneCache();
  entry.promise.then(
    () => {
      entry.settled = true;
    },
    () => {
      entry.settled = true;
      if (panelCache.get(key) === entry) panelCache.delete(key);
    },
  );
  return attachWaiter(key, entry, signal);
}

/* ── 응답 읽기 ─────────────────────────────────────────────────────────── */

type EntryKey = "headline_entries" | "community_entries" | "report_entries" | "filing_entries";

/** `meta.X` 우선, 없으면 최상위 미러 `X`. 둘 다 없으면 빈 배열. */
export function panelEntries<K extends EntryKey>(
  panel: ContextPanelResponse,
  key: K,
): NonNullable<ContextPanelMeta[K]> {
  const fromMeta = panel.meta?.[key];
  if (fromMeta && fromMeta.length > 0) return fromMeta as NonNullable<ContextPanelMeta[K]>;
  const mirrored = panel[key];
  return (mirrored ?? []) as NonNullable<ContextPanelMeta[K]>;
}

/** 소스 수집 상태 — 없으면 undefined(추측하지 않는다). */
export function panelSource(panel: ContextPanelResponse, match: RegExp) {
  return (panel.sources ?? []).find((s) => match.test(s.source));
}

/**
 * 패널 응답 → 사람이 읽는 사유 목록. **비어 있으면 정상**이라는 뜻이다.
 *
 * `status:"ok"` 를 신선함의 근거로 쓰지 않는다(파일 상단 3번). 판단 근거는
 * `last_refresh_at` 이고, 6시간 넘게 갱신이 없으면 그 사실 자체를 적는다.
 */
export function panelNotes(panel: ContextPanelResponse, label: string): string[] {
  const notes: string[] = [];
  if (panel.status && panel.status !== "ok") notes.push(`${label} 조회 확인 필요`);
  if (panel.stale_reason) notes.push(`${label} 갱신 지연`);
  const age = refreshAgeHours(panel.last_refresh_at);
  if (age != null && age >= 6) {
    notes.push(`${label} 마지막 수집 ${Math.round(age)}시간 전(${formatIsoClock(panel.last_refresh_at)})`);
  }
  return notes;
}

function refreshAgeHours(iso: string | undefined): number | null {
  if (!iso) return null;
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return null;
  return (Date.now() - ms) / 3_600_000;
}

/** ISO(UTC) → 로컬 `YYYY-MM-DD HH:MM`. 파싱 실패 시 원문 그대로. */
export function formatIsoClock(iso: string | undefined): string {
  if (!iso) return "";
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return iso;
  const d = new Date(ms);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

/* ── 시각 파서 ─────────────────────────────────────────────────────────── */

/**
 * 패널이 싣는 시각 문자열 → epoch ms. **포맷이 섞여 들어온다**(실측):
 *  - 국내 매체 헤드라인 / 네이버·토스 커뮤니티: `2026.08.04 00:39`, `2026-08-04 00:58` (KST 로컬)
 *  - 해외 와이어 / 미장 헤드라인:               `2026-08-03 13:39 UTC`
 *  - 미장 StockTwits:                          `2026-08-03T15:52:43Z`
 *  - 씽크풀 일부 항목:                          `08/03` (연도 없음)
 * 해석할 수 없으면 `null` — 로컬 시계로 지어내지 않는다.
 */
export function parsePanelTime(raw: string | undefined): number | null {
  const text = (raw ?? "").trim();
  if (!text) return null;

  const iso = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?(Z|[+-]\d{2}:?\d{2})?$/.exec(text);
  if (iso) {
    const ms = Date.parse(text);
    return Number.isFinite(ms) ? ms : null;
  }

  const full = /^(\d{4})[.\-/](\d{1,2})[.\-/](\d{1,2})[ T](\d{1,2}):(\d{2})(?::(\d{2}))?\s*(UTC)?$/.exec(text);
  if (full) {
    const [, y, mo, d, h, mi, s, utc] = full;
    const at = Date.UTC(Number(y), Number(mo) - 1, Number(d), Number(h), Number(mi), Number(s ?? 0));
    return utc ? at : at - KST_OFFSET_MS;
  }

  const dateOnly = /^(\d{4})[.\-/](\d{1,2})[.\-/](\d{1,2})$/.exec(text);
  if (dateOnly) {
    return (
      Date.UTC(Number(dateOnly[1]), Number(dateOnly[2]) - 1, Number(dateOnly[3])) - KST_OFFSET_MS
    );
  }

  return null;
}

/* ── HTML 엔티티 ──────────────────────────────────────────────────────────
 * 원문(StockTwits·네이버 등)이 HTML 이라 수집기가 태그만 걷어내고 **엔티티는
 * 그대로 둔 채** 실어 보낸다(실측 us/NVDA 30건 중 2건: `&lt;&lt;&lt;Iran …`,
 * `Trump&#39;s`). 그 문자열을 React 로 그리면 화면에 `&lt;` 가 문자 그대로 보인다.
 * 그렇다고 `innerHTML` 로 풀면 커뮤니티 글이라는 **신뢰할 수 없는 입력**에
 * 마크업 실행 경로를 여는 셈이라, 아래처럼 **고정 목록만** 문자로 바꾼다.
 * 숫자 참조는 제어문자·서로게이트를 제외하고 안전한 범위만 허용한다.        */
const NAMED_ENTITIES: Record<string, string> = {
  amp: "&",
  lt: "<",
  gt: ">",
  quot: '"',
  apos: "'",
  nbsp: " ",
};

export function decodeEntities(raw: string): string {
  if (!raw.includes("&")) return raw;
  return raw.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (whole, body: string) => {
    const key = body.toLowerCase();
    if (key[0] !== "#") return NAMED_ENTITIES[key] ?? whole;
    const code =
      key[1] === "x" ? Number.parseInt(key.slice(2), 16) : Number.parseInt(key.slice(1), 10);
    if (!Number.isFinite(code)) return whole;
    // C0/C1 제어문자와 서로게이트 영역은 되돌리지 않는다(표시 깨짐·잘못된 문자열).
    if (code < 0x20 || (code >= 0x7f && code <= 0x9f) || (code >= 0xd800 && code <= 0xdfff)) {
      return whole;
    }
    if (code > 0x10ffff) return whole;
    return String.fromCodePoint(code);
  });
}

/* ── 시간대 ────────────────────────────────────────────────────────────────
 * 패널 시각은 **표기 기준이 소스마다 다르다**(실측):
 *  - 국내 매체 헤드라인 `2026.08.04 00:39`, 네이버·씽크풀 글 `2026-08-03 16:08`,
 *    DART 공시일 `2026-08-03` — 전부 접미사 없는 **KST**.
 *  - 해외 와이어·미장 `2026-08-03 13:39 UTC`, StockTwits `…T15:52:43Z` — UTC 명시.
 * 접미사 없는 값을 `new Date(y, mo, d, …)` 로 만들면 **브라우저 로컬**로 해석되어,
 * KST 가 아닌 환경에서 국내 기사 시각이 통째로 밀리고 UTC 기사와 같은 축에
 * 섞일 때 정렬까지 뒤틀린다. 그래서 파싱은 "접미사 없으면 KST" 로 고정하고,
 * 표시도 로컬이 아니라 KST 로 고정한다 — 국장 데스크의 모든 시각 기준이 KST 라,
 * 접속 위치에 따라 같은 화면이 다르게 보이지 않는 쪽이 맞다.                */
const KST_OFFSET_MS = 9 * 60 * 60 * 1000;

/** epoch ms → `MM-DD HH:MM`(KST 고정). 표에 들어가는 좁은 칸 전용. */
export function formatShortClock(ms: number): string {
  const d = new Date(ms + KST_OFFSET_MS);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${p(d.getUTCMonth() + 1)}-${p(d.getUTCDate())} ${p(d.getUTCHours())}:${p(d.getUTCMinutes())} KST`;
}

/** epoch ms → `MM-DD`(KST 고정). 공시·리포트 발행일 칸 전용. */
export function formatShortDate(ms: number): string {
  const d = new Date(ms + KST_OFFSET_MS);
  return `${String(d.getUTCMonth() + 1).padStart(2, "0")}-${String(d.getUTCDate()).padStart(2, "0")}`;
}

/* ── 마크다운 파서 ─────────────────────────────────────────────────────── */

/**
 * `## 제목` 단위 블록 분해.
 *
 * 커뮤니티 패널은 소스 구분을 **엔트리에 싣지 않는다**(백엔드
 * `panel_meta_content.py:88-146` 의 `extract_community_entries()` 가 `source`
 * 키를 아예 쓰지 않는다 — 프론트 타입의 `source?: string` 은 미구현 선언이다).
 * 그래서 "토스/네이버/씽크풀" 3열을 만들려면 `## ` 헤딩으로 되돌아가야 한다.
 */
export function markdownBlocks(markdown: string): { heading: string; body: string }[] {
  const out: { heading: string; body: string }[] = [];
  const lines = (markdown ?? "").split("\n");
  let heading: string | null = null;
  let buffer: string[] = [];
  const flush = () => {
    if (heading != null) out.push({ heading, body: buffer.join("\n") });
    buffer = [];
  };
  for (const line of lines) {
    const m = /^##\s+(.*)$/.exec(line);
    if (m && !line.startsWith("###")) {
      flush();
      heading = m[1].trim();
      continue;
    }
    if (heading != null) buffer.push(line);
  }
  flush();
  return out;
}

/**
 * `### 제목` + `- Key: value` 불릿 블록 분해.
 *
 * 값이 여러 줄로 이어지는 경우(네이버 종토방 본문)가 있어, 다음 불릿이 나올
 * 때까지의 줄을 같은 키에 이어 붙인다.
 */
export type MarkdownItem = { title: string; fields: Map<string, string> };

export function markdownItems(body: string): MarkdownItem[] {
  const out: MarkdownItem[] = [];
  let current: MarkdownItem | null = null;
  let lastKey: string | null = null;
  for (const line of (body ?? "").split("\n")) {
    const head = /^###\s+(.*)$/.exec(line);
    if (head) {
      if (current) out.push(current);
      current = { title: head[1].trim(), fields: new Map() };
      lastKey = null;
      continue;
    }
    if (!current) continue;
    const bullet = /^-\s+([^:]{1,64}):\s*(.*)$/.exec(line);
    if (bullet) {
      lastKey = bullet[1].trim();
      current.fields.set(lastKey, bullet[2].trim());
      continue;
    }
    if (lastKey && line.trim()) {
      current.fields.set(lastKey, `${current.fields.get(lastKey) ?? ""}\n${line.trim()}`.trim());
    }
  }
  if (current) out.push(current);
  return out;
}

/** `Key: value` 평문 줄 목록 → Map. 기업개요 markdown/섹션이 이 모양이다. */
export function keyValueLines(text: string): Map<string, string> {
  const map = new Map<string, string>();
  for (const raw of (text ?? "").split("\n")) {
    const line = raw.replace(/^[-*]\s+/, "").trim();
    if (!line || line.startsWith("#")) continue;
    const m = /^([^:]{1,64}):\s*(.+)$/.exec(line);
    if (m) map.set(m[1].trim(), m[2].trim());
  }
  return map;
}
