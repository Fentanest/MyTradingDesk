/**
 * 사이드바 스파크라인 계열 — **세션 정합 백필 시드 전용**.
 *
 * ── 왜 백필인가 ────────────────────────────────────────────────────────
 * 스트림 꼬리만으로 그린 곡선은 "방금 몇 초"라 종목끼리 비교가 되지 않고,
 * 스트림이 없는 문맥에서는 영원히 빈 칸이었다(미장이 그랬다). 곡선이 답해야
 * 하는 질문은 "오늘 이 종목이 어떤 모양이었나"지 "방금 얼마였나"가 아니다 —
 * 방금 값은 바로 옆 숫자가 이미 실시간으로 보여준다.
 *
 * ── 시드 소스와 세션 축 (CLAUDE.md 규칙 11·12) ─────────────────────────
 * 시드는 게이트웨이 트렌드 레코더(`/api/markets/trends/today`) 하나만 쓴다.
 * 국장에서 **세션 축이 존재하는 유일한 당일 시계열**이기 때문이다:
 * `regular`/`nxt`/`integrated` 가 각각 다른 파일이고, 각 시리즈는 **그 세션이
 * 열린 구간에만** 기록된다. 실측(2026-08-04 09:55, 같은 종목):
 *   regular    124점  09:00 시작
 *   nxt        223점  08:00 시작
 *   integrated 224점  08:00 시작
 * 즉 세션마다 실제로 다른 계열이다 — 이름만 다른 같은 파일이 아니다.
 *
 * 통합(UN) 피드라면 정규장/NXT 기록 창도 통합 스냅샷으로 기록한다.
 * 레코더가 각 점의 실제 체결 축을 보내고, 곡선 옆에 그 출처를 표시한다.
 *
 * 반대로 **LS 실시간 1분봉(`/api/markets/realtime/candles`)은 쓰지 않는다.**
 * 그쪽은 코드당 키가 하나(`md:candle:{code}:1m`)라 세션 축이 구조적으로 없고,
 * 시간창까지 통합(08:00~20:00)이라 J 탭 곡선에 J 가 열지도 않은 구간이 들어온다.
 * 게이트웨이가 같은 판단으로 J/NX 요청에 통합 틱을 흘리지 않는데(market_redis.go
 * marketRedisStream 의 axis 게이트), 프론트가 우회 경로로 그 값을 되살리면
 * 서버가 세운 계약을 깨는 것이다.
 *
 * ── 라이브 틱을 꼬리에 붙이지 않는 이유 ──────────────────────────────
 * 시세 SSE 는 세션 전환 때 재구독되지만, 직전 연결의 마지막 틱을 새 세션 시드에
 * 섞는 순간 축이 섞일 수 있다. 더 근본적으로 **x축이 왜곡된다.** 시드는 30초
 * 격자의 하루(6~12시간)인데 꼬리는 수십 초다.
 *    시각 없는 `number[]` 를 균등 간격으로 그리므로 꼬리를 24점만 붙여도 곡선
 *    오른쪽 1/3 이 "최근 몇십 초"가 되고, 30초마다 시드가 앞으로 감길 때 그
 * 구간이 통째로 접히며 곡선 전체가 좌우로 출렁인다.
 *
 * 그래서 곡선의 갱신 주기는 레코더 주기(30초)와 같다. 구 데스크가 같은 64px
 * 곡선에서 쓰던 방식과 동일하다(useDeskSidebarTrend).
 */

import {
  getRecordedTrendToday,
  type RecordedTrendMarket,
  type RecordedTrendPoint,
  type RecordedTrendSession,
} from "@/lib/api/trend-recorder";

/**
 * 스파크라인 점 예산. 곡선이 64px 폭(DeskPanels SPARK_W)이고 선 굵기가 1.5px 라
 * 72점이면 x 간격이 64/71 ≈ 0.90px — 선보다 좁아 더 넣어도 굴곡이 안 생긴다.
 * 구 데스크가 같은 64px 곡선에서 고른 상한과 같다(DomesticWatchlistSidebar).
 *
 * 48/24 로 나누는 이유: 하루의 **모양**은 시드가 소유하고, 라이브는 방금 몇 초의
 * 실측 틱만 담당한다. 라이브 몫을 크게 잡으면 5Hz 배치가 하루치를 몇 분 만에
 * 밀어낸다.
 */
export const SPARK_SEED_MAX_POINTS = 72;

/**
 * 백필 시드 — 값 계열, 마지막 기록 시각(ms epoch), **거래일**.
 *
 * `date` 를 함께 들고 있어야 자정을 넘겨 데스크를 켜 둔 화면에서 전일 곡선이
 * "오늘 곡선"으로 계속 그려지는 것을 막을 수 있다. 레코더 응답의 `date` 는
 * 서버가 정한 거래일이라 클라이언트 시계를 믿지 않아도 된다.
 */
export type SparkBasis = { date: string; session?: string; sourceNote?: string };
export type SparkSeed = SparkBasis & { values: number[]; times: number[]; endTs: number };

export type SparkEntry = SparkBasis & {
  seed: number[];
  /**
   * `times[i]` 는 `seed[i]` 의 관측 시각(ms epoch)이다. 값과 **같은 인덱스로**
   * 골라야 공백 표기가 성립한다 — 값만 줄이고 시각을 균등 분배하면 그 순간
   * 없는 시각을 지어내는 것이다(가짜 데이터 금지).
   *
   * 이게 있어야 사이드바 곡선이 기록 공백을 정직하게 그릴 수 있다. 레코더는
   * 장이 열린 구간에만 30초마다 쓰므로 세션 경계에 실제 구멍이 생긴다(실측:
   * 통합 계열 08:49:30 → 09:00:00, NXT 프리마켓 종료~정규장 개장 10분). 시각이
   * 없던 시절엔 그 10분이 30초 구간과 똑같은 폭의 계단 하나로 그려져
   * "한 틱 만에 튀었다"로 오독됐다.
   */
  times: number[];
  /** 시드가 덮는 마지막 시각(ms). 0 = 시드 없음. */
  seedEndTs: number;
};

export type SparkSeedResult = {
  /** 코드 → 시드. **기록이 없는 코드는 키를 생략한다** — "조회했는데 없음"과 */
  /*  "아직 안 물어봄"을 소비자가 구분해야 하기 때문이다. */
  seeds: Record<string, SparkSeed>;
  /** 빈 곡선의 사유(있으면). 지어낸 값으로 메우는 대신 사유를 남긴다. */
  note?: string;
  /** 서버 시계·세션 권위로 요청 축이 열려 있는가. 없으면 서버가 알려 주지 않은 것(미확인). */
  sessionOpen?: boolean;
  /** 열린 축에서 기록이 안 쌓인 종목(데스크 표기 코드) → 서버가 기록 중 건너뛴 사유. */
  skipped?: Record<string, string>;
};

/** 서버 사유 코드 → 화면 문구. 코드를 그대로 노출하지 않는다. */
const SPARK_SKIP_LABEL: Record<string, string> = {
  not_configured: "관심종목 기록 대상 아님",
  symbol_normalize_failed: "종목 코드 정규화 실패",
  exchange_missing: "거래소 정보 없음",
  bus_venue_not_served: "시세 피드가 이 축을 받지 않음",
  bus_read_failed: "시세 버스 조회 실패",
  bus_quote_absent: "시세 버스에 아직 이 종목 시세 없음",
  bus_price_invalid: "수신 가격 이상",
  bus_quote_not_from_trading_day: "수신 시세가 이번 거래일 것이 아님",
  bus_quote_other_session: "수신 시세가 다른 세션 것",
  demand_overflow: "구독 한도 밖으로 밀려 수신 안 됨",
  feed_disconnected: "수신기 연결 끊김 또는 상태 지연",
  feed_status_unknown: "수신기 상태를 읽지 못함",
  subscription_unconfirmed: "수신기가 이 종목 구독 적용을 확인해 주지 않음",
  subscription_failed: "이 종목 구독 적용 실패",
};

/**
 * 정상일 수 있는 사유(첫 체결 전·무거래·거래 정지·세션 전환 직후에는 새 체결이 없다)는
 * 장애로 단정하지 않는다. 나머지는 구독·정규화·버스 실패라 장애다.
 */
const SPARK_WAITING_REASONS = new Set(["bus_quote_absent", "bus_quote_not_from_trading_day", "bus_quote_other_session"]);

function sparkLastRecordText(endTs: number, timeZone: string): string {
  if (!(endTs > 0)) return "없음";
  return new Intl.DateTimeFormat("ko-KR", { timeZone, hour: "2-digit", minute: "2-digit", hour12: false }).format(new Date(endTs));
}

/**
 * 추세선 주석. 열린 축(서버 권위)에서는 수신 장애·조회 실패를 **밝히고**, 닫힌 축에서
 * 저장 곡선이 있으면 새로 받을 것이 없으므로 문구 없이 지난 기록을 보인다(조회 실패 포함).
 * 닫힌 축에 보여 줄 곡선이 아예 없을 때만 사유 한 줄이다. 같은 입력이면 같은 문구다.
 * `lastEndTs` 는 종목별 마지막 기록 시각(ms, 0 = 없음), `hasCurve` 는 저장 곡선이 있는가다.
 */
export function sparkNoteFor(args: {
  codes: string[];
  lastEndTs: (code: string) => number;
  hasCurve: boolean;
  timeZone: string;
  error?: string;
  /** 오류 때는 직전 응답이 알려 준 축 열림 값. */
  sessionOpen?: boolean;
  skipped?: Record<string, string>;
  resultNote?: string;
}): string | null {
  const latest = (codes: string[]) => Math.max(0, ...codes.map(args.lastEndTs));
  const closedWithCurve = args.sessionOpen === false && args.hasCurve;
  if (args.error) {
    if (closedWithCurve) return null;
    const when = `마지막 기록 ${sparkLastRecordText(latest(args.codes), args.timeZone)}`;
    return args.sessionOpen === true ? `수신 끊김 · ${when} · ${args.error}` : `${args.error} · ${when}`;
  }
  if (args.sessionOpen === false) return closedWithCurve ? null : args.resultNote ?? null;
  const parts: string[] = [];
  const line = (code: string) => {
    const reason = args.skipped![code];
    // 대기는 서버가 수신 연결·구독 한도 정상을 확인한 뒤에도 남은 사유뿐이다. 상태를 못 읽으면 정상처럼 보이지 않는다.
    const head = reason === "feed_status_unknown" ? "수신 상태 확인 불가"
      : reason === "subscription_unconfirmed" ? "구독 적용 미확인"
        : SPARK_WAITING_REASONS.has(reason) ? "새 체결 대기" : "수신 끊김";
    return `${code} ${head} · 마지막 기록 ${sparkLastRecordText(args.lastEndTs(code), args.timeZone)} (${SPARK_SKIP_LABEL[reason] ?? reason})`;
  };
  const cut = args.sessionOpen === true ? args.codes.filter(code => args.skipped?.[code]) : [];
  if (cut.length > 0) parts.push(cut.slice(0, 3).map(line).join(" / ") + (cut.length > 3 ? ` 외 ${cut.length - 3}종목` : ""));
  if (args.resultNote) parts.push(args.resultNote);
  return parts.join(" · ") || null;
}

export function emptySparkEntry(): SparkEntry {
  return { seed: [], times: [], seedEndTs: 0, date: "" };
}

function sameNumbers(a: number[], b: number[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

/**
 * 하루치 계열을 스파크라인 점 예산으로 줄인다.
 *
 * 평균/마지막값 버킷팅을 안 쓴 이유: 64px 곡선에서 하루의 정보는 사실상 "고점을
 * 언제 찍고 어디서 꺾였나"뿐인데 그 둘을 먼저 지운다. 여기서는 버킷마다 **직전
 * 출력점에서 더 멀리 벗어난 극값**을 남겨 굴곡을 보존한다. 출력값은 전부 실제
 * 관측가다 — 평균을 만들면 없던 가격을 그리게 된다(가짜 데이터 금지).
 * 값과 시각을 **같은 인덱스로** 골라야 공백 표기가 성립한다 — 값만 줄이고
 * 시각을 균등 분배하면 그 순간 없는 시각을 지어내게 된다(가짜 데이터 금지).
 *
 * 양 끝은 고정한다 — 눈이 먼저 보는 두 점이다. 끝 점은 최신가가 맞지만,
 * **첫 점이 항상 세션 시작가인 것은 아니다**: 레코더는 종목당 2000점 상한이라
 * 30초 간격 기준 약 16.7시간이 지나면 왼쪽 끝이 굴러가는 창의 경계가 된다.
 * 국장 하루(최대 12시간)는 상한 안이지만 미장/연장 세션은 걸릴 수 있다.
 */
export function downsampleSpark(
  values: number[],
  times: number[],
  budget: number,
): { values: number[]; times: number[] } {
  const last = values.length - 1;
  if (budget < 3) {
    if (values.length <= 2) return { values, times };
    return { values: [values[0], values[last]], times: [times[0], times[last]] };
  }
  if (values.length <= budget) return { values, times };
  const inner = budget - 2;
  const size = (values.length - 2) / inner;
  const outValues: number[] = [values[0]];
  const outTimes: number[] = [times[0]];
  for (let i = 0; i < inner; i++) {
    const from = 1 + Math.floor(i * size);
    const to = Math.max(from + 1, 1 + Math.floor((i + 1) * size));
    let lo = from;
    let hi = from;
    for (let j = from + 1; j < to; j++) {
      if (values[j] < values[lo]) lo = j;
      if (values[j] > values[hi]) hi = j;
    }
    const prev = outValues[outValues.length - 1];
    const pick = values[hi] - prev >= prev - values[lo] ? hi : lo;
    outValues.push(values[pick]);
    outTimes.push(times[pick]);
  }
  outValues.push(values[last]);
  outTimes.push(times[last]);
  return { values: outValues, times: outTimes };
}

/**
 * 레코더 포인트 배열 → 시드. 값이 0/음수/NaN 인 점은 버린다(0 하나가 곡선을
 * 바닥까지 끌어내려 하루 모양을 통째로 왜곡한다). 점이 2개 미만이면 시드를
 * 만들지 않는다 — 한 점은 곡선이 아니고, DeskSparkline 도 그리지 않는다.
 */
export function sparkSeedFromPoints(
  points: { timestamp: number; price: number }[],
  date: string,
  budget: number = SPARK_SEED_MAX_POINTS,
): SparkSeed | null {
  const values: number[] = [];
  const times: number[] = [];
  for (const point of points) {
    const price = Number(point.price);
    const ts = Number(point.timestamp);
    if (!Number.isFinite(price) || price <= 0) continue;
    // 시각이 없거나 역행하는 점은 버린다 — x축이 뒤로 접혀 곡선이 스스로를
    // 가로지르고, 공백 판정도 음수 간격 때문에 무너진다.
    if (!Number.isFinite(ts) || ts <= 0) continue;
    if (times.length > 0 && ts <= times[times.length - 1]) continue;
    values.push(price);
    times.push(ts);
  }
  if (values.length < 2) return null;
  const picked = downsampleSpark(values, times, budget);
  return { values: picked.values, times: picked.times, endTs: times[times.length - 1], date };
}

/**
 * 시드를 갈아 끼운다. 값·시각·거래일이 전부 그대로면 **같은 객체**를 돌려준다
 * (불필요한 리렌더를 만들지 않는다). 거래일이 달라지면 통째로 교체되므로,
 * 자정을 넘겨 켜 둔 화면에서 전일 곡선이 남지 않는다.
 */
export function applySparkSeed(entry: SparkEntry, seed: SparkSeed): SparkEntry {
  if (
    entry.seedEndTs === seed.endTs &&
    entry.date === seed.date && entry.session === seed.session && entry.sourceNote === seed.sourceNote &&
    sameNumbers(entry.seed, seed.values)
  ) {
    return entry;
  }
  return {
    seed: seed.values, times: seed.times, seedEndTs: seed.endTs, date: seed.date,
    ...(seed.session !== undefined ? { session: seed.session } : {}),
    ...(seed.sourceNote ? { sourceNote: seed.sourceNote } : {}),
  };
}

/**
 * 화면에 그릴 계열. 시드가 곧 계열이다 — 라이브 꼬리를 붙이지 않는 이유는
 * 파일 상단 "라이브 틱을 꼬리에 붙이지 않는 이유" 참조.
 */
export function sparkSeries(entry: SparkEntry): number[] {
  return entry.seed;
}

/** 곡선 점의 관측 시각(ms). 값 배열과 인덱스가 1:1 이다. 공백 표기가 이걸 쓴다. */
export function sparkTimes(entry: SparkEntry): number[] {
  return entry.times;
}

/**
 * 응답이 실제로 앞으로 나아갔는지 판정하는 지문. 레코더가 쓰지 않는 구간
 * (장 마감·주말)에서 같은 파일을 반복해 내려받지 않도록 폴 간격을 늘리는 근거다.
 */
export function sparkSeedSignature(seeds: Record<string, SparkSeed>): string {
  return Object.keys(seeds)
    .sort()
    .map((code) => `${code}:${seeds[code].date}:${seeds[code].endTs}:${seeds[code].values.length}`)
    .join("|");
}

/* ── 레코더 조회 ───────────────────────────────────────────────────────── */

/** 국장 세션 탭 → 레코더 세션 파일. 서버 normalizeTrendSession 과 1:1. */
export function trendSessionOf(session: string): RecordedTrendSession {
  if (session === "J") return "regular";
  if (session === "NX") return "nxt";
  return "integrated";
}

/**
 * 구독 목록 **전 종목 1콜** 백필(규칙 7). 브로커 호출은 0 이다 — 레코더가 이미
 * 30초마다 배치로 기록해 둔 당일 파일을 서버가 읽어 주는 것뿐이라, 프론트가 이걸
 * 부른다고 KIS/LS 호출량이 늘지 않는다.
 *
 * 응답 심볼 키는 서버가 정규화한 표기다(국장은 `A005930` 처럼 A 접두). 어댑터가
 * 넘긴 `normalizeCode` 로 데스크 표기에 맞춰 되돌린다.
 */
/** One seed decoder and missing-data path; the adapter supplies the exact recorder scope. */
export async function fetchSparkSeeds(args: {
  codes: string[];
  normalizeCode: (raw: string) => string;
  load: (points: number) => Promise<{ date: string; sessionOpen?: boolean; skipped?: Record<string, string>; series: { symbol: string; date?: string; session?: string; points: RecordedTrendPoint[] }[] }>;
  expectedDate?: string;
  budget?: number;
  reportDomesticSource?: boolean;
  missingNote: (missing: number, available: number) => string | undefined;
}): Promise<SparkSeedResult> {
  if (args.codes.length === 0) return { seeds: {} };
  const budget = args.budget ?? SPARK_SEED_MAX_POINTS;
  const response = await args.load(budget * 4);
  const date = response.date.trim();
  const dateMatches = args.expectedDate === undefined ||
    date.replace(/\D/g, "") === args.expectedDate.replace(/\D/g, "");
  const seeds: Record<string, SparkSeed> = {};
  for (const series of dateMatches ? response.series : []) {
    const code = args.normalizeCode(series.symbol ?? "");
    if (!code) continue;
    const points = series.points ?? [];
    const seed = sparkSeedFromPoints(points, series.date?.trim() || date, budget);
    if (!seed) continue;
    const session = series.session ?? "";
    const sourceNote = args.reportDomesticSource ? domesticSparkSource(points, session) : undefined;
    seeds[code] = { ...seed, session, ...(sourceNote ? { sourceNote } : {}) };
  }
  const missing = args.codes.filter(code => !seeds[code]).length;
  const note = missing ? args.missingNote(missing, Object.keys(seeds).length) : undefined;
  const skipped: Record<string, string> = {};
  for (const [symbol, reason] of Object.entries(response.skipped ?? {})) {
    const code = args.normalizeCode(symbol);
    if (code) skipped[code] = reason;
  }
  return {
    seeds,
    note,
    ...(response.sessionOpen !== undefined ? { sessionOpen: response.sessionOpen } : {}),
    ...(Object.keys(skipped).length ? { skipped } : {}),
  };
}

function domesticSparkSource(points: RecordedTrendPoint[], session: string): string | undefined {
  const axes = new Set(points.map(point => point.source_venue));
  const windowVenue = ({ regular: "krx", nxt: "nxt", integrated: "unified" } as Record<string, string>)[session];
  if (windowVenue && axes.size === 1 && axes.has(windowVenue)) return undefined;
  const labels = new Set(Array.from(axes, axis => {
    if (axis === "unified") return "통합(UN)";
    if (axis === "krx") return "KRX";
    if (axis === "nxt") return "NXT";
    return "출처 미기록";
  }));
  return `체결 ${Array.from(labels).join(" / ")}`;
}

export async function fetchRecordedSparkSeeds(args: {
  market: RecordedTrendMarket;
  /** The adapter passes the recorder's selected session, never a fallback session. */
  session?: RecordedTrendSession;
  codes: string[];
  normalizeCode: (raw: string) => string;
  budget?: number;
}): Promise<SparkSeedResult> {
  return fetchSparkSeeds({
    ...args,
    reportDomesticSource: args.market === "domestic",
    load: async points => {
      const response = await getRecordedTrendToday(args.market, args.session, args.codes, points);
      return {
        date: response.data?.date ?? "",
        series: response.data?.series ?? [],
        ...(typeof response.data?.session_open === "boolean" ? { sessionOpen: response.data.session_open } : {}),
        ...(response.data?.skipped ? { skipped: response.data.skipped } : {}),
      };
    },
    missingNote: (missing, available) => available === 0
      ? "추세선 없음 — 장 시작 후부터 기록"
      : `추세선 없음 ${missing}종목 — 30초 간격 기록(구독 직후 최대 1분)`,
  });
}
