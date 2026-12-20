/**
 * 라이브 캔들 → 차트 오버레이 지표/계산 지표 패널 산출 — 국장/미장 공용.
 *
 * SMA/EMA/RSI/볼린저/MACD/Stoch/ATR 은 생성 공용 유틸
 * (`@/generated/frontend-shared/utils/technical-indicators`)을 재사용하고,
 * 거기 없는 WMA 만 여기서 구현한다(mock-market.ts 의 wma 와 같은 정의 —
 * 샘플 시세는 개발 검수 전용이라 컴포넌트 계층에서 import 하지 않고
 * 계약 문서대로 복사했다).
 *
 * 계산 지표 패널(`DeskTechnical`)은 **실캔들에서 산출 가능한 값만** 만든다.
 * 여기 없는 값(예: 실제 데스크 전용 커스텀 지표)은 지어내지 않는다 — 이
 * 파일이 만드는 4그룹(추세/모멘텀/변동성/거래량)+게이지 2종은 전부 아래
 * 수식으로 재현 가능하다.
 */

import {
  computeAtrSeries,
  computeBollingerSeries,
  computeMacdSeries,
  computeRsiSeries,
  computeStochasticSeries,
  exponentialMovingAverage,
  latestDefinedNumber,
  movingAverage,
} from "@/generated/frontend-shared/utils/technical-indicators";
import type {
  DeskCandle,
  DeskIndicators,
  DeskTechnical,
  MarketPresentation,
} from "../types";

export function deskIndicatorPoints(candles: DeskCandle[], arr: (number | null)[]) {
  return candles.map((candle, index) =>
    arr[index] == null
      ? { time: candle.time }
      : { time: candle.time, value: arr[index] },
  );
}

/**
 * Legend/visibility key for an indicator series. Bollinger upper/lower are a
 * single legend toggle (`bb`), while the RSI base line and its extra segments
 * share the `rsi` key.
 */
export function deskIndicatorHiddenKey(key: string): string {
  return key === "bbUpper" || key === "bbLower" ? "bb" : key;
}

export function deskIndicatorSeriesVisible(
  hidden: Record<string, boolean | undefined>,
  key: string,
): boolean {
  return !hidden[deskIndicatorHiddenKey(key)];
}

/**
 * lightweight-charts removes WhitespaceData before drawing a line, so one
 * LineSeries still joins the fulfilled points on both sides of a missing row.
 * Keep every contiguous run in its own render series to make the break real.
 */
export function deskIndicatorSegments(candles: DeskCandle[], arr: (number | null)[]) {
  const segments: { time: number; value: number }[][] = [];
  let current: { time: number; value: number }[] = [];
  candles.forEach((candle, index) => {
    const value = arr[index];
    if (value == null) {
      if (current.length > 0) segments.push(current);
      current = [];
      return;
    }
    current.push({ time: candle.time, value });
  });
  if (current.length > 0) segments.push(current);
  return segments;
}

/** 가중이동평균 — mock-market.ts 의 `wma` 와 동일 정의(생성 유틸에 없음). */
export function weightedMovingAverage(
  src: number[],
  period: number,
): (number | null)[] {
  const denom = (period * (period + 1)) / 2;
  return src.map((_, i) => {
    if (i < period - 1) return null;
    let acc = 0;
    for (let k = 0; k < period; k++) acc += src[i - period + 1 + k] * (k + 1);
    return acc / denom;
  });
}

/** 차트 오버레이/서브패널용 지표 묶음 — DeskChartPanel 계약과 1:1. */
export function buildDeskIndicators(candles: DeskCandle[]): DeskIndicators {
  const close = candles.map((c) => c.close);
  const bb = computeBollingerSeries(close, 20, 2);
  return {
    ma5: movingAverage(close, 5),
    ma20: movingAverage(close, 20),
    ma60: movingAverage(close, 60),
    ma120: movingAverage(close, 120),
    wma30: weightedMovingAverage(close, 30),
    bbUpper: bb.upper,
    bbLower: bb.lower,
    rsi14: computeRsiSeries(close, 14),
  };
}

/**
 * N15-C display indicators. Unknown/unconfirmed rows and missing time slots are
 * hard segment breaks, so a moving window never joins prices across a gap.
 * The returned arrays stay index-aligned with the displayed candle array.
 */
export function buildDeskIndicatorsWithGaps(
  candles: DeskCandle[],
  expectedSpanSeconds: number,
): DeskIndicators {
  const keys: (keyof DeskIndicators)[] = [
    "ma5", "ma20", "ma60", "ma120", "wma30", "bbUpper", "bbLower", "rsi14",
  ];
  const out = Object.fromEntries(keys.map(key => [key, Array(candles.length).fill(null)])) as DeskIndicators;
  let start = 0;
  const flush = (end: number) => {
    if (end <= start) return;
    const computed = buildDeskIndicators(candles.slice(start, end));
    for (const key of keys) {
      for (let offset = 0; offset < end - start; offset++) {
        out[key][start + offset] = computed[key][offset];
      }
    }
  };
  const excluded = (row: DeskCandle | undefined) => row != null && (
    row.estimate != null || row.attribution === "unconfirmed" ||
    (row.evidenceState != null && row.evidenceState !== "final" && row.evidenceState !== "forming")
  );
  for (let index = 0; index <= candles.length; index++) {
    const current = candles[index];
    const previous = candles[index - 1];
    const breakHere =
      index === candles.length ||
      excluded(current) ||
      (previous != null && (
        excluded(previous) ||
        !(expectedSpanSeconds > 0) ||
        current.time - previous.time !== expectedSpanSeconds
      ));
    if (!breakHere) continue;
    flush(index);
    start = excluded(current) ? index + 1 : index;
  }
  return out;
}

/** N개씩 묶어 OHLCV 재집계 — 일봉 → 주(5)/월(21)/년(252) 근사 버킷. */
export function bucketCandles(src: DeskCandle[], size: number): DeskCandle[] {
  if (size <= 1) return src;
  const out: DeskCandle[] = [];
  for (let i = 0; i < src.length; i += size) {
    const slice = src.slice(i, i + size);
    if (!slice.length) break;
    out.push({
      time: slice[0].time,
      open: slice[0].open,
      high: Math.max(...slice.map((c) => c.high)),
      low: Math.min(...slice.map((c) => c.low)),
      close: slice[slice.length - 1].close,
      volume: slice.reduce((a, c) => a + c.volume, 0),
      // 버킷 안에 진행 중 일봉이 하나라도 있으면 그 버킷도 진행 중이다.
      // (차트 라이브 틱은 이 표식이 있는 마지막 봉만 덧칠한다.)
      unsettled: slice.some((c) => c.unsettled === true) || undefined,
    });
  }
  return out;
}

function fmtPct(v: number) {
  return `${v.toFixed(2)}%`;
}

/**
 * 계산 지표 패널 — **일봉** 캔들에서 산출한다(차트 기간과 무관, 실 데스크의
 * DomesticTechnicalCard 도 일봉 기준). 마지막 캔들 종가/거래량을 "당일"로 본다.
 */
export function buildDeskTechnical(
  daily: DeskCandle[],
  presentation: { price: (value: number) => string; qty: MarketPresentation["qty"] },
): DeskTechnical {
  const close = daily.map((c) => c.close);
  const price = close[close.length - 1] ?? 0;

  const maRow = (label: string, series: (number | null)[], role: string) => {
    // 일봉이 기간보다 짧으면 평균이 없다. 0원으로 보이고 「평균선 위」로 칠하지 않는다.
    if (!series.some((value) => typeof value === "number" && Number.isFinite(value))) {
      return { label, value: "—", tone: undefined, role: `${role} · 일봉 부족` };
    }
    const v = latestDefinedNumber(series);
    return {
      label,
      value: presentation.price(v),
      // 현재가가 평균선 위면 상승 톤 — 목업/실 카드와 같은 해석.
      tone: price >= v ? "ds-up" : "ds-down",
      role,
    };
  };

  const ema12 = exponentialMovingAverage(close, 12);
  const ema26 = exponentialMovingAverage(close, 26);
  const macd = computeMacdSeries(close);
  const macdLine = latestDefinedNumber(macd.line);
  const macdSignal = latestDefinedNumber(macd.signal);
  const macdHist = latestDefinedNumber(macd.histogram);
  const rsi = latestDefinedNumber(computeRsiSeries(close, 14));
  const stoch = latestDefinedNumber(computeStochasticSeries(daily, 14, 3).k);
  const atr = latestDefinedNumber(computeAtrSeries(daily, 14));
  const bb = computeBollingerSeries(close, 20, 2);
  const bbUpper = latestDefinedNumber(bb.upper);
  const bbLower = latestDefinedNumber(bb.lower);
  const bbMid = latestDefinedNumber(bb.mid);
  const bbWidth = bbMid > 0 ? ((bbUpper - bbLower) / bbMid) * 100 : 0;

  // 20일 변동성(연율화): 일간 로그수익률 표준편차 × √252.
  const returns: number[] = [];
  for (let i = Math.max(1, close.length - 20); i < close.length; i++) {
    if (close[i - 1] > 0 && close[i] > 0) returns.push(Math.log(close[i] / close[i - 1]));
  }
  const mean = returns.length ? returns.reduce((a, b) => a + b, 0) / returns.length : 0;
  const variance = returns.length
    ? returns.reduce((a, b) => a + (b - mean) ** 2, 0) / returns.length
    : 0;
  const vol20 = Math.sqrt(variance) * Math.sqrt(252) * 100;

  const lastBar = daily[daily.length - 1];
  const lastVolume = lastBar?.volume ?? 0;
  const lastVolumeProvisional = lastBar?.provisional === true;
  const lastVolumeUnsettled = lastBar?.unsettled === true;
  // 정산 전(provisional) 또는 진행 중(unsettled) 마지막 봉의 부분 거래량이
  // 20일 평균을 끌어내리지 않게 직전 확정 봉까지로 계산한다.
  const settledVolumeRows =
    lastVolumeProvisional || lastVolumeUnsettled ? daily.slice(0, -1) : daily;
  const vol20Series = movingAverage(settledVolumeRows.map((c) => c.volume), 20);
  const avgVolume20 = latestDefinedNumber(vol20Series);
  const volumeRatio = avgVolume20 > 0 ? (lastVolume / avgVolume20) * 100 : 0;

  return {
    gauges: [
      { label: "RSI(14)", value: Number(rsi.toFixed(2)), min: 0, max: 100, zones: [30, 70], zoneLabels: ["과매도권", "중립 구간", "과열권"] },
      { label: "스토캐스틱 %K", value: Number(stoch.toFixed(2)), min: 0, max: 100, zones: [20, 80], zoneLabels: ["과매도권", "중립 구간", "과열권"] },
    ],
    groups: [
      { title: "추세", caption: "이동평균과 추세 기준선", rows: [
        maRow("MA5", movingAverage(close, 5), "단기 평균선"),
        maRow("MA20", movingAverage(close, 20), "중기 평균선"),
        maRow("MA60", movingAverage(close, 60), "추세 평균선"),
        maRow("MA120", movingAverage(close, 120), "장기 기준선"),
        maRow("12일 지수이동평균", ema12, "단기 지수선"),
        maRow("26일 지수이동평균", ema26, "중장기 지수선"),
      ]},
      { title: "모멘텀", caption: "과열/침체와 방향성", rows: [
        {
          label: "MACD",
          value: presentation.price(Math.round(macdLine * 100) / 100),
          tone: macdLine >= 0 ? "ds-up" : "ds-down",
          role: `기준선 · 시그널 ${presentation.price(Math.round(macdSignal * 100) / 100)} / 히스토그램 ${presentation.price(Math.round(macdHist * 100) / 100)}`,
        },
        {
          label: "RSI(14)",
          value: rsi.toFixed(2),
          tone: rsi >= 70 ? "ds-up" : rsi <= 30 ? "ds-down" : undefined,
          role: rsi >= 70 ? "과열권" : rsi <= 30 ? "과매도권" : rsi < 40 ? "과매도권 근접" : "중립 구간",
        },
        {
          label: "스토캐스틱 %K",
          value: stoch.toFixed(2),
          tone: stoch >= 80 ? "ds-up" : stoch <= 20 ? "ds-down" : undefined,
          role: stoch >= 80 ? "과열권" : stoch <= 20 ? "과매도권" : "중립 구간",
        },
      ]},
      { title: "변동성", caption: "진폭과 밴드 폭", rows: [
        { label: "평균 진폭(14)", value: presentation.price(Math.round(atr * 100) / 100), role: "평균 진폭" },
        { label: "볼린저 밴드 폭", value: fmtPct(bbWidth), role: `밴드 폭 (상단 ${presentation.price(bbUpper)} / 하단 ${presentation.price(bbLower)})` },
        { label: "20일 변동성", value: fmtPct(vol20), role: "연율화" },
      ]},
      { title: "거래량", caption: "수급 체력 확인", rows: [
        { label: "거래량", value: `${presentation.qty(lastVolume)}주`, role: lastVolumeProvisional ? "잠정(정산 전)" : lastVolumeUnsettled ? "진행 중 봉 기준" : "최근 봉 기준" },
        { label: "20일 평균 거래량", value: `${presentation.qty(Math.round(avgVolume20))}주`, role: lastVolumeProvisional ? "잠정(정산 전) · 직전 확정 봉 기준" : lastVolumeUnsettled ? "하루 전체 기준" : `평균 대비 ${Math.round(volumeRatio)}%` },
      ]},
    ],
  };
}
