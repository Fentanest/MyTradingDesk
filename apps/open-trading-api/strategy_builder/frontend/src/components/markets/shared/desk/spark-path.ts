/**
 * 스파크라인 기하 — 사이드바 64×20 곡선의 **좌표를 만드는 순수 계층**.
 *
 * ── 왜 분리했나 ────────────────────────────────────────────────────────
 * 종전 `sparklinePoints()` 는 `number[]` 를 균등 간격으로 이어 붙였다. 즉
 * **곡선의 x축이 "몇 번째 점"이지 "몇 시"가 아니었다.** 그래서 기록이 끊긴
 * 구간(국장 통합 계열의 08:49:30 → 09:00:00 10분 공백, 미장 KST 09:00~10:00
 * 60분 공백)이 평범한 한 칸 계단으로 그려졌고, 화면은 "한 틱 만에 튀었다"로
 * 읽혔다. 없는 관측을 있는 것처럼 이어 그린 셈이라 가짜 데이터에 가깝다.
 *
 * 이제 각 점이 `ts`(초 epoch)를 들고 오므로 x 를 **시간 비례**로 놓고, 공백은
 * 아래 세 가지를 함께 쓴다:
 *   (1) 시간 비례 x  — 공백이 실제 시간 비율만큼 폭을 차지한다
 *   (2) 선 끊기      — 그 구간에 관측이 없다는 것을 명시적 기호로 낸다
 *                      (`DeskSeriesChart.segmentsOf` 가 결측 `null` 에 쓰는 규약과 동일)
 *   (3) 공백 음영    — 끊긴 구간에 세로 띠. **(1)+(2)만으로는 안 보이기 때문이다.**
 *
 * (3)이 없으면 정직함이 사용자에게 도달하지 않는다. 실측 기준으로 계산하면
 * 국장 통합 12분 공백은 관측 구간이 390분일 때 12/390×64 = 1.97px, 마감 후
 * 720분까지 늘어나면 1.07px 다 — 선 굵기(1.5px)보다 얇아 선 구멍이 stroke 에
 * 묻힌다. 같은 1.07px 라도 **높이 20px 를 다 쓰는 세로 띠**면 읽힌다. 폭은
 * 여전히 실제 시간 비율이라 과장이 아니다.
 *
 * ── 임계값: 왜 고정 12분이 아니라 계열 박자에 맞추나 ────────────────────
 * 공백 판정은 `max(절대하한, 3 × 중앙 Δts)` 다.
 *  - 절대하한 = (3슬롯 + 1) × 3분 = **12분**. 실측(000660, 2026-08-04 14:30)에서
 *    J 계열은 330분 구간에 111봉으로 결측 0, 통합(UN) 계열은 390분 구간에 128봉
 *    으로 결측 3(08:51/08:54/08:57)이었다 — 유동 종목의 유일한 결측이 정확히
 *    "3슬롯짜리 세션 경계"였다. 2슬롯(9분)은 여유가 없고 4슬롯(15분)은 그 유일한
 *    공백을 놓친다. 저장소 선례도 같은 눈금이다
 *    (`domestic-ticker-data.ts` INTRADAY_TREND_BACKFILL_MAX_GAP_MS = 8분).
 *  - 중앙 Δts 배수를 함께 두는 이유는 둘이다.
 *    (a) **저유동 종목이 조각나지 않게**(CLAUDE.md 규칙 15). 3분봉이 30분에 한 번
 *        찍히는 종목에서 10분 구멍은 그 종목의 평상 박자이지 사건이 아니다.
 *        고정 12분이면 곡선이 20조각으로 부서진다.
 *    (b) **상류 다운샘플이 박자를 늘려도 없는 공백을 만들지 않게.** 상류가 하루치
 *        봉을 인덱스 균등 버킷으로 72점까지 줄이면 점 간격이 ~10분이 되고, 버킷
 *        양 끝의 극값이 뽑히면 인접 두 점이 20분 떨어질 수 있다 — 고정 12분
 *        임계라면 그 전부가 "공백"으로 그려진다. 중앙값 기준이면 임계가 함께
 *        올라가 오탐이 사라진다.
 *    대가: 저유동 종목에서는 세션 경계 공백도 그 종목의 박자에 묻혀 안 그려질 수
 *    있다. 세션 달력(장 운영시간)을 받아 "시장 사실인 공백"을 무조건 그리는 것이
 *    더 정확하지만, 이 컴포넌트는 국장/미장 공용이고 세션 달력도 타임존도 받지
 *    않는다 — 없는 근거로 판정하는 대신 계열이 스스로 말하는 박자만 쓴다.
 *
 * 표시 예산(`maxDrawnGaps`)도 같은 이유다. 임계를 넘긴 공백이 많아도 **가장 넓은
 * 3개까지만** 끊고, 나머지는 좌표에서 지우는 대신 `gaps` 에 남겨 라벨로 내보낸다
 * (`describeSparkGeometry`). 곡선이 부서지는 것보다 "공백 12건 중 3건 표시"가
 * 사용자에게 더 정확하게 전달된다.
 *
 * ── 하위호환 ──────────────────────────────────────────────────────────
 * 시각 없는 `number[]` 호출자도 그대로 동작한다. 인덱스를 `bucketSec` 간격의
 * 가짜 시각으로 놓아 **한 경로로 처리**하므로, 공백 없는 계열은 종전
 * `sparklinePoints()` 와 같은 좌표를 낸다(회귀 테스트로 고정). 이때 라벨은
 * 분/시간을 말하지 않는다 — 그 시각은 만들어낸 값이라 표기하면 거짓이 된다.
 */

/**
 * 시각을 든 점. 값 키는 `v`/`value` 를 모두 받는다 — 봉 계약(`{ts,o,h,l,c,v}`)과
 * 시드 계약(`{ts,value}`)이 서로 다른 이름을 쓰고 있어서, 한쪽에 고정하면 다른
 * 쪽 호출자가 조용히 빈 곡선을 받는다.
 */
export type SparkTimePoint = { ts: number; v?: number | null; value?: number | null };

/** 곡선 입력. 레거시 `number[]`(시각 없음)과 시각을 든 계열을 모두 받는다. */
export type SparkInput = readonly number[] | readonly SparkTimePoint[];

/** x축 시간 도메인(초 epoch). 사이드바 전 행이 공유해 행끼리 시간축이 맞는다. */
export type SparkDomain = { t0: number; t1: number };

export type SparkGap = {
  /** 공백 직전 관측 시각 / 다음 관측 시각(초 epoch) */
  fromTs: number;
  toTs: number;
  /** 공백 길이(초) */
  sec: number;
  /** 비어 있는 슬롯 수(`bucketSec` 기준 추정) */
  slots: number;
  /** 64px 축에서의 시작 x 와 폭 */
  x: number;
  w: number;
  /** 선을 끊고 음영을 그렸는가. false = 폭 부족이거나 표시 예산 초과 */
  drawn: boolean;
};

export type SparkGeometry = {
  /** `<polyline points>` 조각들. 공백에서 끊긴다. */
  segments: string[];
  /** 양옆이 모두 공백이라 선이 되지 못한 단독 관측 — 점으로 찍는다(버리지 않는다). */
  dots: { x: number; y: number }[];
  /** 감지한 공백 전부(그리지 않은 것 포함). 라벨이 건수를 정직하게 말하기 위함. */
  gaps: SparkGap[];
  domain: SparkDomain;
  /** 값이 비유한/0 이하라 버린 점 수 */
  dropped: number;
  /** 실제로 그린 점 수 */
  count: number;
  /** 입력이 진짜 시각을 들고 있었는가. false = 인덱스 균등 격자 폴백 */
  timed: boolean;
  /** 관측 구간 길이(초). `timed=false` 면 0 — 만들어낸 시각을 말하지 않는다. */
  spanSec: number;
};

export const SPARK_W = 64;
export const SPARK_H = 20;

/** 곡선 상하 여백(px). 최고/최저가가 테두리에 붙어 잘리지 않게. */
const SPARK_PAD_Y = 2;

/** 기준 슬롯 = 3분봉. 시드 소스가 3분봉이고, 레거시 입력의 가짜 간격도 이 값이다. */
export const SPARK_BUCKET_SEC = 180;

/** 공백으로 볼 최소 연속 결측 슬롯 수(절대하한 = (이 값+1)×bucketSec = 12분). */
export const SPARK_GAP_SLOTS = 3;

/** 계열 박자 배수 — 중앙 Δts 의 이 배를 넘으면 그 종목 기준으로도 공백이다. */
const SPARK_GAP_CADENCE_FACTOR = 3;

/** 이보다 좁은 공백은 끊지 않는다 — 1px 미만 구멍은 어차피 안 보이고 조각만 는다. */
const SPARK_MIN_GAP_PX = 1;

/** 한 곡선에서 끊을 수 있는 최대 공백 수(규칙 15 — 조각난 곡선보다 라벨이 낫다). */
const SPARK_MAX_DRAWN_GAPS = 3;

/**
 * 초 epoch 로 있을 수 없는 값(서기 5138년). 이 위면 ms epoch 로 보고 나눈다 —
 * 봉 계약은 초, 레코더 계약은 ms 라 호출자가 어느 쪽을 넘길지 이 계층에서
 * 확정할 수 없다. 단위를 틀리면 임계가 1000배 어긋나 모든 점이 공백이 된다.
 */
const MS_EPOCH_FLOOR = 1e11;

export type SparkGeometryOptions = {
  width?: number;
  height?: number;
  padY?: number;
  bucketSec?: number;
  gapSlots?: number;
  minGapPx?: number;
  maxDrawnGaps?: number;
  /** 사이드바 공유 도메인. 시각 없는 입력에는 적용하지 않는다(축이 다르다). */
  domain?: SparkDomain | null;
};

type NormPoint = { ts: number; v: number };

function isNumberSeries(input: SparkInput): input is readonly number[] {
  return typeof input[0] === "number";
}

/**
 * 입력 → 오름차순 정규화 계열.
 *
 * 값이 비유한이거나 0 이하인 점은 **그 점만** 버린다. 종전 구현은 하나라도
 * 이상하면 곡선 전체를 버렸는데(`sparklinePoints` 의 조기 return), 그러면 하루
 * 모양이 통째로 사라진다. 0/음수를 버리는 기준은 상류(`sparkSeedFromPoints`)와
 * 같다 — 가격 계열에서 0 하나가 곡선을 바닥까지 끌어내려 모양을 왜곡한다.
 */
function normalizeSeries(
  input: SparkInput,
  bucketSec: number,
): { points: NormPoint[]; dropped: number; timed: boolean } {
  const points: NormPoint[] = [];
  let dropped = 0;
  const timed = !isNumberSeries(input);

  if (!timed) {
    // 시각 없는 레거시 계열 — 인덱스를 bucketSec 간격의 가짜 시각으로 놓는다.
    // 이렇게 해야 공백 판정/좌표 계산이 한 경로로 돌고, 결측 인덱스가 만드는
    // 구멍도 시간 공백과 같은 규칙으로 다뤄진다(3칸 이상 비면 끊긴다).
    (input as readonly number[]).forEach((raw, i) => {
      const v = Number(raw);
      if (!Number.isFinite(v) || v <= 0) {
        dropped += 1;
        return;
      }
      points.push({ ts: i * bucketSec, v });
    });
  } else {
    for (const point of input as readonly SparkTimePoint[]) {
      const ts = Number(point?.ts);
      const v = Number(point?.v ?? point?.value);
      if (!Number.isFinite(ts) || !Number.isFinite(v) || v <= 0) {
        dropped += 1;
        continue;
      }
      points.push({ ts, v });
    }
    // ms epoch 방어(위 MS_EPOCH_FLOOR 주석). 계열 전체를 같은 단위로 본다 —
    // 한 계열 안에서 단위가 섞이는 소스는 없다.
    if (points.some((p) => Math.abs(p.ts) >= MS_EPOCH_FLOOR)) {
      for (const p of points) p.ts /= 1000;
    }
    points.sort((a, b) => a.ts - b.ts);
    // 같은 시각이 두 번 오면 나중 값을 남긴다(재조회로 같은 봉이 갱신된 경우).
    let write = 0;
    for (let i = 0; i < points.length; i += 1) {
      if (write > 0 && points[write - 1].ts === points[i].ts) points[write - 1] = points[i];
      else points[write++] = points[i];
    }
    points.length = write;
  }

  return { points, dropped, timed };
}

/** 중앙값(입력 배열을 복사해 정렬 — 호출자 배열을 건드리지 않는다). */
function median(values: number[]): number {
  if (values.length === 0) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 === 1 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

/**
 * 사이드바 전 행이 공유할 시간 도메인. 시각을 든 계열만 본다 — 레거시
 * `number[]` 는 축이 인덱스라 같은 도메인에 얹으면 다른 시간대의 곡선이 된다.
 *
 * 공유 도메인을 쓰는 이유: 행마다 자기 구간으로 64px 를 꽉 채우면 모든 곡선이
 * 같은 폭이 되어 "이 종목은 NXT 구간에 아예 기록이 없다"가 화면에서 사라진다.
 * 반대로 세션 창 전체(장 시작~장 종료)로 고정하면 장중에는 오른쪽이 늘 비어
 * 64px 를 낭비한다 — 그래서 관측된 전체 구간을 공유 도메인으로 쓴다.
 */
export function sparkDomainOf(
  inputs: readonly (SparkInput | undefined | null)[],
  bucketSec: number = SPARK_BUCKET_SEC,
): SparkDomain | null {
  let t0 = Infinity;
  let t1 = -Infinity;
  for (const input of inputs) {
    if (!input || input.length === 0 || isNumberSeries(input)) continue;
    const { points } = normalizeSeries(input, bucketSec);
    if (points.length === 0) continue;
    if (points[0].ts < t0) t0 = points[0].ts;
    if (points[points.length - 1].ts > t1) t1 = points[points.length - 1].ts;
  }
  return t1 > t0 ? { t0, t1 } : null;
}

/**
 * 곡선 좌표 + 공백. 점이 2개 미만이면 `null` — 한 점은 곡선이 아니다(종전 계약).
 */
export function sparkGeometry(
  input: SparkInput | undefined | null,
  options: SparkGeometryOptions = {},
): SparkGeometry | null {
  if (!input || input.length === 0) return null;

  const width = options.width ?? SPARK_W;
  const height = options.height ?? SPARK_H;
  const padY = options.padY ?? SPARK_PAD_Y;
  const bucketSec = options.bucketSec ?? SPARK_BUCKET_SEC;
  const gapSlots = options.gapSlots ?? SPARK_GAP_SLOTS;
  const minGapPx = options.minGapPx ?? SPARK_MIN_GAP_PX;
  const maxDrawnGaps = options.maxDrawnGaps ?? SPARK_MAX_DRAWN_GAPS;

  const { points, dropped, timed } = normalizeSeries(input, bucketSec);
  if (points.length < 2) return null;

  const own = { t0: points[0].ts, t1: points[points.length - 1].ts };
  // 공유 도메인은 시각을 든 계열에만 적용한다. 축이 다른 계열에 남의 도메인을
  // 씌우면 곡선이 통째로 엉뚱한 위치로 간다.
  const shared = options.domain;
  const domain = timed && shared && shared.t1 > shared.t0 ? shared : own;
  if (!(domain.t1 > domain.t0)) return null;

  const tSpan = domain.t1 - domain.t0;
  const xOf = (ts: number) => {
    const x = ((ts - domain.t0) / tSpan) * width;
    // 공유 도메인 계산과 곡선 데이터가 한 프레임 어긋날 수 있다(시드 폴 경합).
    // 그때 좌표가 뷰박스 밖으로 나가 잘리는 대신 가장자리에 붙인다.
    return x < 0 ? 0 : x > width ? width : x;
  };

  let min = points[0].v;
  let max = points[0].v;
  for (const p of points) {
    if (p.v < min) min = p.v;
    if (p.v > max) max = p.v;
  }
  const vSpan = max - min;
  // 전 구간 같은 값이면 가운데 가로선(범위 0 나눗셈 방지) — 종전과 같은 규칙.
  const yOf = (v: number) =>
    vSpan === 0 ? height / 2 : height - padY - ((v - min) / vSpan) * (height - padY * 2);

  // ── 공백 감지 ────────────────────────────────────────────────────────
  const deltas: number[] = [];
  for (let i = 1; i < points.length; i += 1) deltas.push(points[i].ts - points[i - 1].ts);
  const floorSec = (gapSlots + 1) * bucketSec;
  const gapSec = Math.max(floorSec, SPARK_GAP_CADENCE_FACTOR * median(deltas));

  const gaps: (SparkGap & { index: number })[] = [];
  for (let i = 1; i < points.length; i += 1) {
    const sec = points[i].ts - points[i - 1].ts;
    if (sec < gapSec) continue;
    const x = xOf(points[i - 1].ts);
    gaps.push({
      fromTs: points[i - 1].ts,
      toTs: points[i].ts,
      sec,
      slots: Math.max(1, Math.round(sec / bucketSec) - 1),
      x,
      w: xOf(points[i].ts) - x,
      drawn: false,
      index: i,
    });
  }

  // 넓은 순으로 예산만큼만 끊는다. 나머지는 지우지 않고 `drawn:false` 로 남겨
  // 라벨이 "몇 건이 표시 생략됐는지"까지 말할 수 있게 한다.
  const drawable = gaps.filter((g) => g.w >= minGapPx);
  drawable.sort((a, b) => b.w - a.w);
  const breakAt = new Set<number>();
  for (const gap of drawable.slice(0, maxDrawnGaps)) {
    gap.drawn = true;
    breakAt.add(gap.index);
  }
  gaps.sort((a, b) => a.fromTs - b.fromTs);

  // ── 조각 만들기 ──────────────────────────────────────────────────────
  const segments: string[] = [];
  const dots: { x: number; y: number }[] = [];
  let run: { x: number; y: number }[] = [];
  const flush = () => {
    if (run.length >= 2) segments.push(run.map((p) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(" "));
    else if (run.length === 1) dots.push(run[0]);
    run = [];
  };
  for (let i = 0; i < points.length; i += 1) {
    if (breakAt.has(i)) flush();
    run.push({ x: xOf(points[i].ts), y: yOf(points[i].v) });
  }
  flush();

  return {
    segments,
    dots,
    gaps: gaps.map((g) => ({
      fromTs: g.fromTs, toTs: g.toTs, sec: g.sec, slots: g.slots, x: g.x, w: g.w, drawn: g.drawn,
    })),
    domain,
    dropped,
    count: points.length,
    timed,
    spanSec: timed ? own.t1 - own.t0 : 0,
  };
}

/** 초 → 사람이 읽는 길이. 라벨 전용이라 반올림해도 판단이 바뀌지 않는다. */
function durationText(sec: number): string {
  const minutes = Math.round(sec / 60);
  if (minutes < 1) return `${Math.max(1, Math.round(sec))}초`;
  if (minutes < 60) return `${minutes}분`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest === 0 ? `${hours}시간` : `${hours}시간 ${rest}분`;
}

/**
 * 곡선을 말로 옮긴다 — `title` 툴팁과 `aria-label` 에 쓴다.
 *
 * 64px 폭에서 1px 남짓한 공백은 봤어도 몇 분인지 읽을 수 없고, 폭 부족으로
 * 아예 안 그린 공백도 있다. 그 사실을 그림에만 맡기지 않고 글로도 내보낸다
 * (사이드바가 `sparkNote` 로 사유를 화면에 내보내는 규약과 같은 계열).
 *
 * 시각 없는 입력(`timed=false`)에는 분/시간을 말하지 않는다. 그 간격은 이
 * 모듈이 인덱스로 만들어낸 값이라 시간처럼 말하면 지어낸 진술이 된다.
 */
export function describeSparkGeometry(geometry: SparkGeometry): string {
  const parts: string[] = [`${geometry.count}점`];
  if (geometry.timed && geometry.spanSec > 0) parts.push(`${durationText(geometry.spanSec)} 구간`);

  if (geometry.gaps.length === 0) {
    parts.push("기록 공백 없음");
  } else {
    const widest = geometry.gaps.reduce((a, b) => (b.sec > a.sec ? b : a));
    const hidden = geometry.gaps.filter((g) => !g.drawn).length;
    const head = geometry.timed
      ? `기록 공백 ${geometry.gaps.length}건(최대 ${durationText(widest.sec)})`
      : `기록 공백 ${geometry.gaps.length}곳`;
    parts.push(hidden > 0 ? `${head} · ${hidden}건은 폭이 좁아 표시 생략` : head);
  }

  if (geometry.dropped > 0) parts.push(`값 없는 점 ${geometry.dropped}개 제외`);
  return parts.join(" · ");
}
