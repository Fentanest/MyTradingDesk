/**
 * 시장 전체 투자자 매매추이 — SSE 구독 + 시계열 스토어.
 *
 * 게이트웨이 `/api/markets/realtime/investor-stream?market=&venue=` 는 LS 피드가
 * `md:investor:{venue}:{market}` 에 publish 하는 정규화 프레임(BMT/NBT/UBT)을
 * `event: investor` 네임드 이벤트로 흘린다. 프레임은 **당일 누적 스냅샷**이라
 * 재연결 갭에도 손실이 없다(다음 프레임이 누적 전체를 다시 준다).
 *
 * ── 이 파일이 스토어까지 들고 있는 이유 ────────────────────────────────
 * 수급 카드의 곡선(`marketInvestorIntradaySeries`)에는 **두 소스**가 들어온다.
 *   (a) KRX KIS 0403 영속 이력 또는 NXT/통합 LS t1602 — 기준선(baseline)
 *   (b) 실시간 SSE 프레임      — 최신 분 증분
 * 두 경로가 각자 카드를 통째로 만들면 60초 폴링이 스트림 증분을 덮어쓴다.
 * 그래서 **하나의 라벨 맵**에 둘 다 병합하고, 카드는 그 맵에서만 빌드한다.
 *
 * ── 세션 문맥 격리 (CLAUDE.md 규칙 12) ─────────────────────────────────
 * 스토어 키에 거래소(K/N/U)와 시장(kospi/kosdaq)을 둘 다 넣는다. 문맥이 바뀌면
 * 이전 키를 통째로 버려서 다른 거래소/시장 값이 한 시계열에 섞이지 않게 한다.
 * 여기에 더해 **프레임 자신이 밝힌 축**(snap.exchange/snap.market)을 키와 대조해
 * 어긋나면 버린다 — 세션 탭을 바꾼 직후 이전 구독의 잔여 프레임이 늦게 도착해도
 * 새 세션 곡선에 섞이지 않게(frameMatchesKey).
 *
 * ── 거래일 격리 ────────────────────────────────────────────────────────
 * 두 소스 모두 라벨이 "HH:MM"뿐이라 날짜 축이 없다. 탭을 열어둔 채 자정을 넘기면
 * 전일 09:00~15:30 라벨이 그대로 남아(상한 600 > 하루치 ~466) 오늘 곡선에 섞인다.
 * 그래서 버킷마다 거래일(KST YYYYMMDD)을 들고 있다가 날짜가 바뀌면 통째로 버린다.
 *
 * ── 단위 ────────────────────────────────────────────────────────────────
 * 스토어는 **백만원**으로 보관한다(조회형 t1602 · 실시간 정규화값의 공통 단위).
 * 2026-09-02 이전 당일 Redis entry는 feed가 raw 백만원에 ×100을 적용했다.
 * `value_scale`로 그 배율을 되돌려 canonical raw 백만원으로 병합하므로, 롤링 배포
 * 중 legacy entry가 t1602 기준선을 100배 값으로 덮지 못한다.
 * 억원 환산은 카드로 나갈 때 한 번만 한다 — 같은 카드의 0403 스냅샷 바와
 * 눈금을 맞추기 위함.
 */

import { buildApiUrl } from "@/lib/api/client";
import type {
  InvestorTimeTrendRow,
  LsRealtimeInvestorBreakdown,
  LsRealtimeInvestorSnapshot,
  LsRealtimeInvestorVenue,
} from "@/lib/api/market";
import { formatKstYmd } from "@/lib/markets/shared/desk-format";
import type { DeskFlow } from "../types";
import { openDeskSse } from "./stream";
import { nowTimeLabel } from "./types";

/** 라벨 상한 — 30초 2행 다운샘플 기준 하루치를 넉넉히 덮는다. */
const SERIES_MAX_LABELS = 600;

/**
 * 실시간 프레임 "살아 있음" 판정 창(ms).
 * 2026-08-03 09:03~09:11 장중 실측에서 타깃당 8분/16프레임(≈30초 간격)이었으므로
 * 3분이면 정상 흐름에서 끊기지 않고, 스트림이 끊기면 그 다음 카드 갱신에서 드러난다.
 * 이 값은 **화면 note 문구**(실시간 반영 여부)에만 쓰이고 데이터 병합에는 관여하지 않는다.
 */
const REALTIME_FRESH_MS = 3 * 60_000;

/* ── 스토어 ────────────────────────────────────────────────────────────── */

export type InvestorSeriesKey = `${"K" | "N" | "U"}:${"kospi" | "kosdaq"}`;

/** 카드에 실리는 주체 필드 — 조회형/실시간이 공유하는 이름(core-engine InvestorBreakdown). */
type InvestorField =
  | "individual"
  | "foreign_total"
  | "institution_total"
  | "securities"
  | "invest_trust"
  | "private_fund"
  | "bank"
  | "insurance"
  | "merchant_bank"
  | "pension_fund";

/**
 * 주체 필드 → LS 실시간 슬롯 코드(`tjjcodeN` 값).
 * 실시간 프레임은 등장하지 않은 주체를 0 으로 채워 보내므로, `slot_codes` 에
 * 없는 주체는 "정보 없음(null)"으로 떨어뜨려 0 과 구분한다.
 * 코드 정의 근거: t1602/t1621/t1665 (계약서 §2.2).
 */
const INVESTOR_SLOT_CODE: Record<InvestorField, string> = {
  individual: "0008",
  foreign_total: "0017",
  institution_total: "0018",
  securities: "0001",
  invest_trust: "0003",
  private_fund: "0000",
  bank: "0004",
  insurance: "0002",
  merchant_bank: "0005",
  pension_fund: "0006",
};

/** 카드 계약(types.ts marketInvestorIntradaySeries)의 그룹/라벨 — 기존 그대로. */
const SERIES_SPEC: {
  title: "주체" | "기관 세부";
  series: { label: string; field: InvestorField }[];
}[] = [
  {
    title: "주체",
    series: [
      { label: "개인", field: "individual" },
      { label: "외국인", field: "foreign_total" },
      { label: "기관계", field: "institution_total" },
    ],
  },
  {
    // 라벨은 같은 카드의 0403 스냅샷 바와 동일 명명(증권→금융투자).
    title: "기관 세부",
    series: [
      { label: "금융투자", field: "securities" },
      { label: "투신", field: "invest_trust" },
      { label: "사모펀드", field: "private_fund" },
      { label: "은행", field: "bank" },
      { label: "보험", field: "insurance" },
      { label: "종금", field: "merchant_bank" },
      { label: "기금", field: "pension_fund" },
    ],
  },
];

type InvestorPoint = {
  /** LS 원문 시각(HHMMSS+2) — 같은 라벨 재수신 시 역행 프레임을 막는 키. */
  time: string;
  /** 백만원 단위. 정보 없음은 null. */
  values: Partial<Record<InvestorField, number | null>>;
};

/** 한 문맥의 시계열 — 거래일(KST YYYYMMDD) + 라벨 맵. */
type InvestorBucket = {
  date: string;
  points: Map<string, InvestorPoint>;
  /** 조회형/영속 기준선이 실제로 한 번 병합됐는가. SSE-only 말단선 차단에 사용. */
  baselineReady: boolean;
  /**
   * 마지막 **실시간 프레임** 병합 시각(로컬 ms). 조회형 기준선만 채운 버킷은 null.
   * note 문구가 "실시간 반영 중"인지 "조회형 폴링만"인지를 가르는 유일한 근거다 —
   * venue 매핑이 있다는 사실만으로 "+ 실시간" 이라고 쓰면 게이트웨이가 아직 그 타깃을
   * 열지 않은 구간에서 거짓 라벨이 된다.
   */
  realtimeAt: number | null;
};

/** 문맥(거래소:시장)별 버킷. 모듈 스코프 — 폴링/스트림이 같은 저장소를 본다. */
const seriesStore = new Map<InvestorSeriesKey, InvestorBucket>();

/**
 * 현재 KST 거래일(YYYYMMDD). 브라우저 로컬 타임존과 무관하게 서울 기준으로 끊는다
 * — 조회형은 `day=today`(= KRX 당일), 실시간은 피드가 실어 보내는 `date` 필드가
 * 둘 다 KST 달력일이라 같은 축이어야 한다.
 */
export function investorTradeDateKST(at: Date = new Date()): string {
  return formatKstYmd(at);
}

/**
 * 문맥 버킷을 가져온다. 거래일이 바뀌었으면 **통째로 버리고** 새로 만든다 —
 * 전일 라벨이 오늘 곡선에 남지 않게(자정을 넘긴 탭, 개장 전 백필 모두 해당).
 */
function bucketFor(key: InvestorSeriesKey, date: string): InvestorBucket {
  const bucket = seriesStore.get(key);
  if (bucket && bucket.date === date) return bucket;
  const fresh: InvestorBucket = {
    date,
    points: new Map<string, InvestorPoint>(),
    baselineReady: false,
    realtimeAt: null,
  };
  seriesStore.set(key, fresh);
  return fresh;
}

/** 라벨 상한 초과분(가장 오래된 것부터) 정리. 라벨은 HH:MM 고정폭이라 문자열 비교로 충분. */
function trimBucket(bucket: Map<string, InvestorPoint>): void {
  if (bucket.size <= SERIES_MAX_LABELS) return;
  const labels = Array.from(bucket.keys()).sort();
  for (const label of labels.slice(0, bucket.size - SERIES_MAX_LABELS)) {
    bucket.delete(label);
  }
}

function finite(value: number | null | undefined): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

/**
 * 프레임이 **스스로 밝힌 축**(exchange/market)이 이 시계열 키와 같은가.
 *
 * 세션 탭을 바꾸면 이전 타깃 구독을 닫고 새로 열지만, 닫히기 직전에 큐에 있던
 * 프레임이 한 박자 늦게 콜백으로 들어올 수 있다. 그걸 그대로 병합하면 한 곡선에
 * 두 거래소(K/N/U) 값이 섞인다(규칙 12). 그래서 키와 대조해 어긋나면 버린다.
 *
 * 필드가 비어 있는 프레임(구버전 페이로드)은 "판단 근거가 없을 뿐"이므로 통과시킨다
 * — 없는 근거로 데이터를 지우지 않는 건 slot_codes 처리와 같은 원칙이다.
 */
function frameMatchesKey(key: InvestorSeriesKey, snap: LsRealtimeInvestorSnapshot): boolean {
  const [keyExchange, keyMarket] = key.split(":");
  const frameExchange = (snap.exchange ?? "").trim().toUpperCase();
  if (frameExchange && frameExchange !== keyExchange) return false;
  const frameMarket = (snap.market ?? "").trim().toLowerCase();
  if (frameMarket && frameMarket !== keyMarket) return false;
  return true;
}

/** 문맥이 바뀌면 통째로 버린다 — 다른 거래소/시장 값이 한 시계열에 섞이지 않게(규칙 12). */
export function resetInvestorSeries(key: InvestorSeriesKey): void {
  seriesStore.delete(key);
}

/**
 * 이 문맥의 곡선에 **실시간 프레임이 실제로 반영되고 있는가**.
 * note 문구 전용 판정이다(`kr.ts` investorSeriesNote). venue 매핑 유무가 아니라
 * "프레임이 최근 REALTIME_FRESH_MS 안에 들어왔는가"를 본다 — 게이트웨이가 아직
 * 해당 타깃을 열지 않았거나(승격 반영 전) 장 마감이라 프레임이 없는 구간에서
 * "+ 실시간" 이라고 표기하지 않기 위함.
 */
export function investorRealtimeFresh(
  key: InvestorSeriesKey,
  at: number = Date.now(),
): boolean {
  const realtimeAt = seriesStore.get(key)?.realtimeAt;
  return realtimeAt != null && at - realtimeAt < REALTIME_FRESH_MS;
}

/** KRX에서 KIS 영속 기준선보다 SSE가 먼저 와 말단 두 점만 그리는 것을 막는다. */
export function investorBaselineReady(key: InvestorSeriesKey): boolean {
  return seriesStore.get(key)?.baselineReady === true;
}

/**
 * 조회형 t1602 rows 로 기준선을 채운다. 같은 라벨은 조회형 값이 우선한다
 * (단위가 확정된 소스). 그 뒤 도착하는 실시간 프레임이 다시 최신값으로 덮는다.
 */
export function mergeInvestorBaseline(
  key: InvestorSeriesKey,
  rows: InvestorTimeTrendRow[],
): void {
  // 조회형은 `day=today` 로만 부른다(kr.ts) — 즉 rows 의 거래일은 KST 당일이다.
  const bucket = bucketFor(key, investorTradeDateKST());
  const points = bucket.points;
  for (const row of rows) {
    const label = row.label;
    if (!label) continue;
    const values: InvestorPoint["values"] = {};
    for (const group of SERIES_SPEC) {
      for (const spec of group.series) {
        values[spec.field] = finite(row.investors?.[spec.field]);
      }
    }
    // 30초 2행(같은 HH:MM)은 누적 계열이라 뒤 행이 그 분의 값이다 — 덮어쓰기.
    points.set(label, { time: row.time ?? "", values });
  }
  bucket.baselineReady = points.size > 0;
  trimBucket(points);
}

/**
 * SSE 프레임(또는 Redis 시계열 백필) 1건을 라벨 기준 append/replace.
 * 역행(더 오래된 time) 프레임은 버린다.
 *
 * 거래일은 프레임의 `date`(피드가 KST 로 산출)를 그대로 신뢰한다. 없는 경우(구버전
 * 페이로드)에만 현재 KST 거래일로 본다 — 그때는 전일 백필을 걸러낼 단서가 없으므로
 * 게이트웨이의 당일 필터가 1차 방어선이다.
 */
export function mergeInvestorFrame(
  key: InvestorSeriesKey,
  snap: LsRealtimeInvestorSnapshot,
): void {
  const label = snap.label;
  if (!label || snap.present === false) return;
  if (!frameMatchesKey(key, snap)) return;
  const bucket = bucketFor(key, (snap.date ?? "").trim() || investorTradeDateKST());
  const points = bucket.points;
  const previous = points.get(label);
  const time = snap.time ?? "";
  // 재시작 직후 등 같은 라벨이 2건 이상 올 수 있다 — time 기준 last-wins.
  if (previous && time && previous.time && time < previous.time) return;

  const present = new Set(snap.slot_codes ?? []);
  // slot_codes 자체가 비면 "등장 여부 정보가 없는" 것이지 "전부 미등장"이 아니다
  // — 그때는 값을 그대로 받는다(구분 단서가 없을 뿐 곡선은 유지돼야 한다).
  const knowsPresence = present.size > 0;
  const net = snap.net_value as Partial<LsRealtimeInvestorBreakdown> | undefined;
  const valueScale = finite(snap.value_scale);
  // raw UBT/BMT/NBT 금액 == t1602 백만원임이 3-leg fixture로 확정됐다. feed가
  // 실어 보낸 applied scale을 되돌려야 legacy ×100 Redis entry도 같은 축이 된다.
  const toCanonicalMillion = (value: number | null | undefined): number | null => {
    const parsed = finite(value);
    if (parsed == null) return null;
    return valueScale != null && valueScale > 0 ? parsed / valueScale : parsed;
  };
  const values: InvestorPoint["values"] = {};
  for (const group of SERIES_SPEC) {
    for (const spec of group.series) {
      // slot_codes 에 없는 주체는 프레임의 0 이 "정보 없음"이므로 null 로 둔다.
      values[spec.field] =
        !knowsPresence || present.has(INVESTOR_SLOT_CODE[spec.field])
          ? toCanonicalMillion(net?.[spec.field])
          : null;
    }
  }
  points.set(label, { time, values });
  // 실시간 경로로 들어온 프레임만 여기를 갱신한다(조회형 기준선은 건드리지 않는다).
  bucket.realtimeAt = Date.now();
  trimBucket(points);
}

/**
 * 카드 계약(`DeskFlow["marketInvestorIntradaySeries"]`)으로 빌드.
 * 스토어는 백만원, 카드는 억원 — 환산은 여기서 한 번만 한다.
 */
export function buildInvestorSeriesPatch(
  key: InvestorSeriesKey,
  note: string,
): DeskFlow["marketInvestorIntradaySeries"] | null {
  const bucket = seriesStore.get(key)?.points;
  if (!bucket || bucket.size === 0) return null;
  const labels = Array.from(bucket.keys()).sort();
  const eok = (value: number | null | undefined): number | null =>
    typeof value === "number" && Number.isFinite(value) ? Math.round(value / 100) : null;
  return {
    times: labels,
    groups: SERIES_SPEC.map((group) => ({
      title: group.title,
      series: group.series.map((spec) => ({
        label: spec.label,
        values: labels.map((label) => eok(bucket.get(label)?.values[spec.field])),
      })),
    })),
    unit: "억원",
    asOf: nowTimeLabel(),
    note,
  };
}

/* ── SSE 구독 ──────────────────────────────────────────────────────────── */

/**
 * 시장 전체 투자자 추이 SSE — 게이트웨이 `/api/markets/realtime/investor-stream`.
 *
 * 재연결 규약은 `tape.ts` 와 같되 **한 가지가 다르다**: 이 엔드포인트는 비 2xx 로
 * 즉시 거절될 수 있다(허용목록 밖 타깃은 400, Redis 미구성이면 503). EventSource
 * 규약상 비 2xx 응답은 **재연결 없이 즉시 CLOSED** 라서, 오류 횟수만 세면
 * errorStreak 이 1 에서 멈추고 스트림이 조용히 죽는다. 그래서 readyState 로
 * "영구 실패"를 구분해 곧바로 알리고 백오프 재시도로 넘긴다 — 뒤늦게 조건이
 * 갖춰지면 그 재시도에서 자동으로 붙는다.
 *
 * 2026-08-03 승격으로 J/NX/UN × 코스피/코스닥 6조합이 전부 게이트웨이 허용목록에
 * 들어왔으므로, 정상 배포에서 이 경로로 오는 건 사실상 인프라 오류(503)뿐이다.
 *
 * 어느 경우든 조회형 60초 폴링이 카드를 계속 채운다(폴백 유지, 규칙 11).
 */
export function openDeskInvestorStream(
  market: "kospi" | "kosdaq",
  venue: LsRealtimeInvestorVenue,
  onSnapshot: (snap: LsRealtimeInvestorSnapshot) => void,
  onDown: (error: string) => void,
): () => void {
  const url = buildApiUrl(
    `/api/markets/realtime/investor-stream?market=${encodeURIComponent(market)}&venue=${encodeURIComponent(venue)}`,
  );
  return openDeskSse(url, {
    // 네임드 이벤트(`event: investor`) — 게이트웨이 계약 그대로.
    events: {
      investor: (data) => {
        try {
          const snap = JSON.parse(data) as LsRealtimeInvestorSnapshot;
          if (!snap || snap.present === false) return;
          onSnapshot(snap);
        } catch {
          // 손상 프레임은 버린다.
        }
      },
    },
    onDown,
    labels: {
      connectFailed: "투자자 추이 스트림 연결 실패",
      rejected: `${venue}:${market} 실시간 투자자 추이 스트림 거절됨 — 60초 폴링 유지`,
      retrying: "투자자 추이 스트림 재연결 중 — 60초 폴링 유지",
    },
  });
}
