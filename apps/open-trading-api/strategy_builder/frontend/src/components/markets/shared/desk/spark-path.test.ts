import assert from "node:assert/strict";
import test from "node:test";

import {
  SPARK_BUCKET_SEC,
  SPARK_H,
  SPARK_W,
  describeSparkGeometry,
  sparkDomainOf,
  sparkGeometry,
  type SparkGeometry,
  type SparkTimePoint,
} from "./spark-path";

/* ── 헬퍼 ──────────────────────────────────────────────────────────────── */

/** 종전 `DeskPanels.sparklinePoints()` 원본 — 회귀 비교 기준(복사본). */
function legacySparklinePoints(values: number[]): string | null {
  if (values.length < 2) return null;
  let min = values[0];
  let max = values[0];
  for (const v of values) {
    if (!Number.isFinite(v)) return null;
    if (v < min) min = v;
    if (v > max) max = v;
  }
  const span = max - min;
  const stepX = values.length > 1 ? SPARK_W / (values.length - 1) : 0;
  return values
    .map((v, i) => {
      const y = span === 0 ? SPARK_H / 2 : SPARK_H - 2 - ((v - min) / span) * (SPARK_H - 4);
      return `${(i * stepX).toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
}

/** 09:00 시작 3분봉 n개(초 epoch). 국장 J 계열 모양. */
const OPEN_TS = 1_754_269_200; // 2026-08-04 09:00 KST 상당 — 값 자체는 상대만 쓴다
function bars(count: number, price: (i: number) => number, from = OPEN_TS): SparkTimePoint[] {
  return Array.from({ length: count }, (_, i) => ({
    ts: from + i * SPARK_BUCKET_SEC,
    v: price(i),
  }));
}

function must(geometry: SparkGeometry | null): SparkGeometry {
  assert.ok(geometry, "기하가 null 이면 안 되는 케이스");
  return geometry;
}

const drawn = (g: SparkGeometry) => g.gaps.filter((x) => x.drawn);

/* ── 회귀: 공백 없는 계열은 종전과 같은 좌표 ──────────────────────────── */

test("시각 없는 number[] 는 종전 sparklinePoints 와 완전히 같은 좌표를 낸다", () => {
  const values = Array.from({ length: 72 }, (_, i) => 100 + Math.sin(i / 5) * 7 + i * 0.3);
  const geometry = must(sparkGeometry(values));
  assert.equal(geometry.segments.length, 1);
  assert.equal(geometry.segments[0], legacySparklinePoints(values));
  assert.equal(geometry.timed, false);
  assert.equal(geometry.gaps.length, 0);
});

test("등간격 시각 계열도 종전과 같은 좌표를 낸다(x 는 시간 비례지만 결과가 일치)", () => {
  const prices = Array.from({ length: 111 }, (_, i) => 200_000 + (i % 13) * 50);
  const geometry = must(sparkGeometry(bars(111, (i) => prices[i])));
  assert.equal(geometry.segments.length, 1, "J 111봉은 결측이 없어 한 조각이다");
  assert.equal(geometry.segments[0], legacySparklinePoints(prices));
  assert.equal(geometry.gaps.length, 0);
  assert.equal(geometry.count, 111);
});

test("전 구간 같은 값이면 가운데 가로선(0 나눗셈 방지) — 종전 규칙 유지", () => {
  const geometry = must(sparkGeometry(bars(10, () => 5_000)));
  for (const pair of geometry.segments[0].split(" ")) {
    assert.equal(pair.split(",")[1], (SPARK_H / 2).toFixed(1));
  }
});

/* ── 점 2개 미만은 그리지 않는다(기존 계약) ───────────────────────────── */

test("점이 2개 미만이면 null", () => {
  assert.equal(sparkGeometry([]), null);
  assert.equal(sparkGeometry([100]), null);
  assert.equal(sparkGeometry(bars(1, () => 100)), null);
  assert.equal(sparkGeometry(undefined), null);
  // 유효값이 1개로 줄어드는 경우도 마찬가지.
  assert.equal(sparkGeometry([0, 100, Number.NaN]), null);
});

test("모든 점이 같은 시각이면 x 도메인이 0이라 그리지 않는다", () => {
  assert.equal(sparkGeometry([{ ts: OPEN_TS, v: 1 }, { ts: OPEN_TS, v: 2 }]), null);
});

/* ── 실측 공백: 국장 통합(UN) 08:00 시작, 08:49~09:00 결측 ────────────── */

/**
 * 실측(000660, 2026-08-04 14:30): UN 계열은 08:00~14:30 390분 구간에 128봉으로
 * 131슬롯 중 3슬롯(08:51/08:54/08:57)이 비어 있었다 — NXT 프리마켓 종료와
 * 정규장 개장 사이의 세션 경계다.
 */
function unifiedSeries(): SparkTimePoint[] {
  const preOpen = OPEN_TS - 60 * 60; // 08:00
  const out: SparkTimePoint[] = [];
  for (let i = 0; i < 17; i += 1) out.push({ ts: preOpen + i * SPARK_BUCKET_SEC, v: 200_000 + i * 10 }); // 08:00~08:48
  for (let i = 0; i < 111; i += 1) out.push({ ts: OPEN_TS + i * SPARK_BUCKET_SEC, v: 201_000 + i * 5 }); // 09:00~14:30
  return out;
}

test("통합 계열의 12분 세션 경계 공백에서 선이 끊기고 음영이 생긴다", () => {
  const series = unifiedSeries();
  assert.equal(series.length, 128, "실측 봉 수와 같은 모양");
  const geometry = must(sparkGeometry(series));
  assert.equal(geometry.segments.length, 2, "공백을 사이에 두고 두 조각");
  assert.equal(geometry.gaps.length, 1);
  assert.equal(geometry.gaps[0].slots, 3, "빈 슬롯 3개(08:51/08:54/08:57)");
  assert.equal(geometry.gaps[0].sec, 12 * 60);
  assert.equal(geometry.gaps[0].drawn, true);
  assert.equal(geometry.dots.length, 0);
});

test("공백은 균등 x 한 칸이 아니라 실제 시간 비율만큼 폭을 차지한다", () => {
  const series = unifiedSeries();
  const geometry = must(sparkGeometry(series));
  const gap = geometry.gaps[0];
  // 균등 x 였다면 128점에서 한 칸 = 64/127 ≈ 0.50px.
  const uniformStep = SPARK_W / (series.length - 1);
  assert.ok(gap.w > uniformStep * 3, `공백 폭 ${gap.w} 는 균등 한 칸(${uniformStep})보다 훨씬 넓다`);
  // 390분 구간에서 12분 = 64 * 12/390 ≈ 1.97px.
  assert.ok(Math.abs(gap.w - (SPARK_W * 12) / 390) < 0.01, `실제 폭 ${gap.w}`);
});

test("미장 60분 공백은 12분 공백보다 확연히 넓다", () => {
  // KST 09:00~10:00 이 닫히는 미장 계열: 앞 40봉 / 60분 공백 / 뒤 40봉.
  const head = bars(40, (i) => 100 + i);
  const tail = bars(40, (i) => 140 + i, head[39].ts + 60 * 60);
  const geometry = must(sparkGeometry([...head, ...tail]));
  assert.equal(geometry.segments.length, 2);
  assert.equal(geometry.gaps[0].sec, 3_600);
  const total = tail[39].ts - head[0].ts;
  assert.ok(Math.abs(geometry.gaps[0].w - (SPARK_W * 3_600) / total) < 0.01);
  assert.ok(geometry.gaps[0].w > 8, `60분 공백 폭 ${geometry.gaps[0].w}px 는 눈에 보인다`);
});

/* ── 임계값 경계 ──────────────────────────────────────────────────────── */

test("임계 경계: Δts 12분이면 끊고 11분 59초면 잇는다", () => {
  const build = (gapSec: number) => {
    const head = bars(30, (i) => 100 + i);
    const tail = bars(30, (i) => 130 + i, head[29].ts + gapSec);
    return must(sparkGeometry([...head, ...tail]));
  };
  assert.equal(build(12 * 60).segments.length, 2, "12분 = 결측 3슬롯 → 끊는다");
  assert.equal(build(12 * 60 - 1).segments.length, 1, "11분 59초 → 잇는다");
  assert.equal(build(12 * 60 - 1).gaps.length, 0);
});

test("결측 2슬롯(9분)은 공백으로 보지 않는다 — 조각 파편화 방지", () => {
  const head = bars(30, (i) => 100 + i);
  const tail = bars(30, (i) => 130 + i, head[29].ts + 9 * 60);
  const geometry = must(sparkGeometry([...head, ...tail]));
  assert.equal(geometry.segments.length, 1);
});

test("시각 없는 계열도 연속 결측 3칸부터 끊는다(인덱스를 슬롯으로 본다)", () => {
  const two = [1, 2, 3, Number.NaN, Number.NaN, 6, 7, 8];
  assert.equal(must(sparkGeometry(two)).segments.length, 1, "2칸 결측은 잇는다");
  const three = [1, 2, 3, Number.NaN, Number.NaN, Number.NaN, 7, 8, 9];
  const geometry = must(sparkGeometry(three));
  assert.equal(geometry.segments.length, 2, "3칸 결측은 끊는다");
  assert.equal(geometry.dropped, 3);
  assert.equal(geometry.timed, false);
});

/* ── 저유동성 종목: 조각조각 나지 않는다(규칙 15) ─────────────────────── */

test("30분에 한 번 찍히는 저유동 종목은 조각나지 않는다", () => {
  // 3분봉 계약이지만 실제로는 30분(10슬롯)에 한 번만 체결된 종목.
  // 고정 12분 임계였다면 전 구간(19곳)이 공백이 되어 곡선이 통째로 부서진다.
  const series = Array.from({ length: 20 }, (_, i) => ({
    ts: OPEN_TS + i * 30 * 60,
    v: 3_000 + (i % 5) * 20,
  }));
  const geometry = must(sparkGeometry(series));
  assert.equal(geometry.gaps.length, 0, "그 종목의 평상 박자는 공백이 아니다");
  assert.equal(geometry.segments.length, 1);
});

test("저유동 종목이라도 자기 박자의 3배를 넘는 구멍은 끊는다", () => {
  const head = Array.from({ length: 10 }, (_, i) => ({ ts: OPEN_TS + i * 30 * 60, v: 3_000 + i }));
  const tail = Array.from({ length: 10 }, (_, i) => ({
    ts: head[9].ts + 2 * 60 * 60 + i * 30 * 60,
    v: 3_100 + i,
  }));
  const geometry = must(sparkGeometry([...head, ...tail]));
  assert.equal(geometry.segments.length, 2);
  assert.equal(geometry.gaps[0].sec, 2 * 60 * 60);
});

test("상류가 인덱스 균등 다운샘플로 박자를 늘려도 없는 공백을 만들지 않는다", () => {
  // 240봉을 72점으로 인덱스 압축하면 점 간격이 ~10분이 되고, 버킷 양 끝 극값이
  // 뽑히면 인접 두 점이 20분까지 벌어진다. 고정 12분 임계면 그 전부가 오탐이다.
  const series: SparkTimePoint[] = [];
  let ts = OPEN_TS;
  for (let i = 0; i < 72; i += 1) {
    series.push({ ts, v: 1_000 + (i % 9) * 3 });
    ts += (i % 2 === 0 ? 20 : 3) * 60; // 20분/3분 교대 — 중앙 Δts 는 그 사이
  }
  const geometry = must(sparkGeometry(series));
  assert.equal(geometry.gaps.length, 0);
  assert.equal(geometry.segments.length, 1);
});

test("표시 예산: 공백이 많아도 최대 3곳까지만 끊고 나머지는 라벨로 남긴다", () => {
  // 임계를 확실히 넘는 큰 공백 6개(전부 균일 박자 위에 얹는다).
  const series: SparkTimePoint[] = [];
  let ts = OPEN_TS;
  for (let block = 0; block < 7; block += 1) {
    for (let i = 0; i < 20; i += 1) {
      series.push({ ts, v: 1_000 + block * 10 + i });
      ts += SPARK_BUCKET_SEC;
    }
    ts += (30 + block) * 60; // 블록마다 다른 폭 — 넓은 순 선별을 검증
  }
  const geometry = must(sparkGeometry(series));
  assert.equal(geometry.gaps.length, 6, "감지는 전부 한다");
  assert.equal(drawn(geometry).length, 3, "끊는 것은 3곳까지");
  assert.equal(geometry.segments.length, 4);
  // 가장 넓은 3개가 선택된다.
  const widest = [...geometry.gaps].sort((a, b) => b.sec - a.sec).slice(0, 3);
  for (const gap of widest) assert.equal(gap.drawn, true);
  assert.match(describeSparkGeometry(geometry), /3건은 폭이 좁아 표시 생략/);
});

/* ── 가독 하한 ────────────────────────────────────────────────────────── */

test("폭 1px 미만 공백은 끊지 않고 기록만 남긴다", () => {
  // 도메인이 하루(24시간)로 넓어진 상태의 12분 공백 = 64 * 12/1440 ≈ 0.53px.
  const head = bars(30, (i) => 100 + i);
  const tail = bars(30, (i) => 130 + i, head[29].ts + 12 * 60);
  const series = [...head, ...tail];
  const domain = { t0: series[0].ts, t1: series[0].ts + 24 * 60 * 60 };
  const geometry = must(sparkGeometry(series, { domain }));
  assert.equal(geometry.gaps.length, 1, "감지는 한다");
  assert.equal(geometry.gaps[0].drawn, false, "1px 미만이라 끊지 않는다");
  assert.equal(geometry.segments.length, 1);
  assert.match(describeSparkGeometry(geometry), /1건은 폭이 좁아 표시 생략/);
});

test("마감 후 720분 도메인의 12분 공백은 1px 을 넘어 계속 끊는다", () => {
  const series = unifiedSeries();
  const domain = { t0: series[0].ts, t1: series[0].ts + 720 * 60 };
  const geometry = must(sparkGeometry(series, { domain }));
  const gap = geometry.gaps[0];
  assert.ok(Math.abs(gap.w - (SPARK_W * 12) / 720) < 0.01, `폭 ${gap.w}px`);
  assert.ok(gap.w >= 1);
  assert.equal(gap.drawn, true);
  assert.equal(geometry.segments.length, 2);
});

/* ── 공유 도메인 ──────────────────────────────────────────────────────── */

test("공유 도메인: 짧은 계열은 64px 를 다 쓰지 않는다(기록 없는 구간이 드러난다)", () => {
  const long = bars(128, (i) => 100 + i, OPEN_TS - 60 * 60); // 08:00 시작
  const short = bars(60, (i) => 100 + i, OPEN_TS); // 09:00 시작
  const domain = sparkDomainOf([long, short]);
  assert.ok(domain);
  assert.equal(domain.t0, long[0].ts);
  assert.equal(domain.t1, long[127].ts);

  const geometry = must(sparkGeometry(short, { domain }));
  const firstX = Number(geometry.segments[0].split(" ")[0].split(",")[0]);
  assert.ok(firstX > 5, `09:00 시작 계열은 왼쪽에서 떨어져 시작한다(x=${firstX})`);
});

test("공유 도메인은 시각 없는 계열에는 적용하지 않는다(축이 다르다)", () => {
  const values = [10, 11, 12, 13];
  const domain = { t0: OPEN_TS, t1: OPEN_TS + 8 * 60 * 60 };
  const geometry = must(sparkGeometry(values, { domain }));
  assert.equal(geometry.segments[0], legacySparklinePoints(values));
});

test("sparkDomainOf 는 시각 없는 계열만 있으면 null 을 준다", () => {
  assert.equal(sparkDomainOf([[1, 2, 3], undefined, []]), null);
  assert.equal(sparkDomainOf([]), null);
});

test("도메인 밖 점은 잘리는 대신 가장자리에 붙는다(시드 폴 경합 방어)", () => {
  const series = bars(20, (i) => 100 + i);
  const domain = { t0: series[5].ts, t1: series[15].ts };
  const geometry = must(sparkGeometry(series, { domain }));
  const xs = geometry.segments[0].split(" ").map((p) => Number(p.split(",")[0]));
  for (const x of xs) assert.ok(x >= 0 && x <= SPARK_W, `x=${x}`);
});

/* ── 방어 계층 ────────────────────────────────────────────────────────── */

test("값 키는 v/value 둘 다 받는다", () => {
  const byV = must(sparkGeometry(bars(10, (i) => 100 + i)));
  const byValue = must(
    sparkGeometry(Array.from({ length: 10 }, (_, i) => ({ ts: OPEN_TS + i * SPARK_BUCKET_SEC, value: 100 + i }))),
  );
  assert.equal(byValue.segments[0], byV.segments[0]);
});

test("ms epoch 로 들어와도 같은 결과를 낸다(단위 오판으로 전부 공백이 되지 않는다)", () => {
  const sec = unifiedSeries();
  const ms = sec.map((p) => ({ ts: p.ts * 1000, v: p.v }));
  const a = must(sparkGeometry(sec));
  const b = must(sparkGeometry(ms));
  assert.deepEqual(b.segments, a.segments);
  assert.equal(b.gaps[0].sec, 12 * 60);
});

test("역순·중복 시각은 정규화한다(중복은 나중 값이 이긴다)", () => {
  const geometry = must(
    sparkGeometry([
      { ts: OPEN_TS + 360, v: 30 },
      { ts: OPEN_TS, v: 10 },
      { ts: OPEN_TS + 180, v: 99 },
      { ts: OPEN_TS + 180, v: 20 },
    ]),
  );
  assert.equal(geometry.count, 3);
  assert.equal(geometry.segments.length, 1);
  // 10 → 20 → 30 이면 균등 상승이라 y 가 아래에서 위로 단조 감소한다.
  const ys = geometry.segments[0].split(" ").map((p) => Number(p.split(",")[1]));
  assert.ok(ys[0] > ys[1] && ys[1] > ys[2], `y=${ys.join(",")}`);
});

test("비유한/0 이하 값은 그 점만 버린다 — 곡선 전체를 버리지 않는다(회귀)", () => {
  const series: SparkTimePoint[] = bars(10, (i) => 100 + i);
  series[4] = { ts: series[4].ts, v: 0 };
  series[5] = { ts: series[5].ts, v: Number.NaN };
  const geometry = must(sparkGeometry(series));
  assert.equal(geometry.count, 8);
  assert.equal(geometry.dropped, 2);
  assert.equal(geometry.segments.length, 1, "2칸 결측은 임계 미만이라 잇는다");
  assert.match(describeSparkGeometry(geometry), /값 없는 점 2개 제외/);
  // 종전 구현은 여기서 곡선 전체를 버렸다.
  assert.equal(legacySparklinePoints(series.map((p) => Number(p.v))), null);
});

test("양옆이 모두 공백인 단독 관측은 점으로 남는다(버리지 않는다)", () => {
  const head = bars(20, (i) => 100 + i);
  const lone = { ts: head[19].ts + 60 * 60, v: 150 };
  const tail = bars(20, (i) => 160 + i, lone.ts + 60 * 60);
  const geometry = must(sparkGeometry([...head, lone, ...tail]));
  assert.equal(geometry.segments.length, 2);
  assert.equal(geometry.dots.length, 1);
  assert.ok(geometry.dots[0].x > 0 && geometry.dots[0].x < SPARK_W);
});

/* ── 라벨 ─────────────────────────────────────────────────────────────── */

test("라벨은 구간 길이와 공백 건수를 말한다", () => {
  const geometry = must(sparkGeometry(unifiedSeries()));
  assert.equal(describeSparkGeometry(geometry), "128점 · 6시간 30분 구간 · 기록 공백 1건(최대 12분)");
});

test("공백이 없으면 라벨이 그렇게 말한다", () => {
  const geometry = must(sparkGeometry(bars(111, (i) => 200_000 + i)));
  assert.equal(describeSparkGeometry(geometry), "111점 · 5시간 30분 구간 · 기록 공백 없음");
});

test("시각 없는 계열의 라벨은 분/시간을 말하지 않는다(만들어낸 시각이라서)", () => {
  const values = [1, 2, 3, Number.NaN, Number.NaN, Number.NaN, 7, 8, 9];
  const label = describeSparkGeometry(must(sparkGeometry(values)));
  assert.equal(label, "6점 · 기록 공백 1곳 · 값 없는 점 3개 제외");
  assert.doesNotMatch(label, /분|시간|초/);
});

/*
 * 실측 회귀 — 국장 세션 경계 공백은 **모듈 기본 하한 바로 아래**로 빠져나간다.
 *
 * 트렌드 레코더는 30초마다 쓰는데(market_trends.go marketTrendTickInterval),
 * 실측된 통합 계열의 공백은 08:49:30 → 09:00:00 = 630초(10.5분)다. 모듈 기본값
 * bucketSec=180(3분봉 전제)이면 절대하한이 (3+1)×180 = 720초라 이 공백이 **안 걸린다**.
 * 소비자가 소스 박자(30초)를 넘겨야 하한이 (3+1)×30 = 120초가 되어 잡힌다.
 * DeskPanels 의 SPARK_SOURCE_CADENCE_SEC 가 그 역할이고, 이 테스트가 그 계약이다.
 */
test("실측 국장 세션 경계 공백(10.5분/30초 박자)은 소스 박자를 주면 끊긴다", () => {
  const pts: { ts: number; v: number }[] = [];
  let t = Math.floor(Date.UTC(2026, 7, 3, 23, 0, 0) / 1000); // 08:00 KST, 초 epoch
  for (let i = 0; i < 100; i += 1) {
    pts.push({ ts: t, v: 1_600_000 + i * 100 });
    t += 30;
  }
  t += 600; // 직전 점과의 간격이 630초가 되도록
  for (let i = 0; i < 100; i += 1) {
    pts.push({ ts: t, v: 1_602_000 - i * 80 });
    t += 30;
  }

  // 기본값(3분봉 전제)으로는 놓친다 — 이게 이 테스트의 존재 이유다.
  const missed = sparkGeometry(pts, {})!;
  assert.equal(missed.gaps.length, 0, "기본 하한 720초에서는 630초 공백이 안 걸린다");
  assert.equal(missed.segments.length, 1);

  // 소스 박자를 주면 잡힌다.
  const g = sparkGeometry(pts, { bucketSec: 30 })!;
  assert.equal(g.gaps.length, 1);
  assert.equal(g.gaps[0].sec, 630);
  assert.equal(g.gaps[0].drawn, true, "폭이 1px 을 넘으므로 실제로 끊겨야 한다");
  assert.ok(g.gaps[0].w > 1, `공백 폭 ${g.gaps[0].w}px`);
  assert.equal(g.segments.length, 2, "선이 두 조각으로 끊겨야 한다");
});
