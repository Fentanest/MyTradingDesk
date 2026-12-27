/**
 * 차트 라이브 봉 판정 — **순수 규칙만** 담는다(React·차트 라이브러리 무관).
 *
 * 사용자 제보 3("2에서 변하는 가격이 차트에 반영되지 않는다")을 고치면서 생긴
 * 반대편 위험을 막는 곳이다: 반영을 켜면 이번엔 **이미 마감된 봉**에 현재가를
 * 덧칠하게 된다. 그래서 "어느 봉이 진행 중인가"를 여기 한 곳에서만 정하고,
 * 캔버스 갱신 경로와 헤더 시/고/저/종 readout 이 **같은 함수**를 쓴다.
 */

import { parseMinuteInterval } from "@/generated/frontend-shared/strategy/strategy-timeframes";
import type { DeskCandle } from "../types";
import type { OverseasDeskChart } from "@/lib/api/overseas-market";
import {
  isTimeWindowAxis,
  type DeskLiveAxis,
  type DeskLiveBarPolicy,
  type DeskLiveTick,
} from "./types";

/**
 * 라이브 표본을 **어디까지 쓸 수 있는가** — 축 하나로 판정하는 순수 규칙.
 *
 *  - `full`       : 봉 축과 표본 축이 같다. 가격도 거래량도 쓴다.
 *  - `price-only` : 축을 확정할 수 없다. 가격만 쓰고 거래량은 손대지 않는다.
 *  - `drop`       : 표본을 통째로 버린다.
 *
 * 왜 `drop` 이 필요한가(규칙 12 세션 혼입 금지):
 * 거래소 축(국장 J/NX/UN)에서는 계열이 **하루 전체**를 덮으므로 마지막 봉이 곧
 * 최신 봉이고, 축이 달라도 가격은 그 종목의 현재가라 유효하다(LS 는 통합 단일
 * 채널이라 여기서 가격까지 막으면 J/NX 탭이 영구히 멈춘다). 그런데 시각 창 축
 * (미장 세션)에서는 계열이 **그 창으로 이미 잘려 있다.** 예컨대 정규장 진행 중에
 * 프리마켓 탭을 보면 마지막 봉이 09:27 이고, 여기에 10:15 정규장 틱을 먹이면
 * `planLiveBar` 가 `09:27 + n×버킷 = 10:15` 에 봉을 연다 — 프리마켓 곡선
 * 오른쪽에 정규장 봉이 자란다. 축을 못 읽는 표본도 같이 버린다: "이 창의
 * 체결"이라는 근거가 없으면 그리지 않는다(없는 봉보다 틀린 봉이 나쁘다).
 */
export type LiveSampleGate = "full" | "price-only" | "drop";

export function liveSampleGate(
  candleAxis: DeskLiveAxis | null | undefined,
  sampleAxis: DeskLiveAxis | null | undefined,
): LiveSampleGate {
  if (candleAxis != null && sampleAxis != null && candleAxis === sampleAxis) return "full";
  if (isTimeWindowAxis(candleAxis)) return "drop";
  return "price-only";
}

/**
 * 계열별 overlay 계약을 축 판정보다 먼저 적용한다.
 *
 * - `off`: 빈 축 응답, KR 장후 시간외 보기 등 라이브 틱 overlay 비활성.
 * - `exact_axis_period`: 국장 D/W/M/Y. 봉 축과 표본 축이 둘 다 존재하고 정확히
 *   일치할 때만 `full`, 그 외(축 불일치·미상)는 `drop`(J/NX/UN 축 혼입 금지).
 * - `official_regular_daily`: 미장 D/W/M/Y. 정규장(`regular`) 축 표본만 허용한다.
 * - `server_authority`: 분봉. 기존 세션 축 규칙을 그대로 따른다.
 */
export function liveSampleGateForPolicy(
  policy: DeskLiveBarPolicy,
  candleAxis: DeskLiveAxis | null | undefined,
  sampleAxis: DeskLiveAxis | null | undefined,
): LiveSampleGate {
  if (policy === "off") return "drop";
  // The all-session path has a stronger generation/time/basis gate below.
  if (policy === "desk_all_sessions") return "drop";
  if (policy === "exact_axis_period") {
    return candleAxis != null && sampleAxis != null && candleAxis === sampleAxis ? "full" : "drop";
  }
  if (policy === "official_regular_daily") {
    return sampleAxis === "regular" ? "full" : "drop";
  }
  return liveSampleGate(candleAxis, sampleAxis);
}

export type DeskAllSessionTickPlan =
  | { kind: "update"; rowIndex: number; tradeTs: number }
  | { kind: "drop" };

/** N15 chart ticks require the server forming binding; receipt time is irrelevant. */
export function planDeskAllSessionTick(
  chart: OverseasDeskChart | null | undefined,
  rows: readonly DeskCandle[],
  symbol: string,
  timeframe: string,
  tick: DeskLiveTick,
): DeskAllSessionTickPlan {
  const forming = chart?.forming;
  if (
    !chart || chart.state !== "available" || !forming ||
    chart.symbol !== symbol.trim().toUpperCase() || chart.period !== timeframe ||
    tick.code !== chart.symbol || tick.requestGeneration !== chart.requestGeneration ||
    forming.requestGeneration !== chart.requestGeneration ||
    forming.contentGeneration !== chart.contentGeneration ||
    tick.tradeTs == null || !Number.isSafeInteger(tick.tradeTs) ||
    tick.tradeTs < forming.ts || tick.tradeTs >= forming.tsEnd ||
    tick.axis !== forming.session || !tick.priceBasis || tick.priceBasis !== forming.priceBasis ||
    forming.rowIndex !== rows.length - 1
  ) return { kind: "drop" };
  const row = rows[forming.rowIndex];
  if (
    !row || row.time !== forming.ts || row.finality === "final" ||
    row.attribution === "unconfirmed"
  ) return { kind: "drop" };
  return { kind: "update", rowIndex: forming.rowIndex, tradeTs: tick.tradeTs };
}

/** 분봉이면 버킷 분 수, 아니면 null — `DeskChartPanel.deskIntervalMinutes` 와 동일 규약. */
export function chartIntervalMinutes(timeframe: string): number | null {
  return timeframe.endsWith("m") ? parseMinuteInterval(timeframe) : null;
}

/** 일봉 `time`(거래일 UTC 자정 epoch) → `YYYY-MM-DD`. */
export function isoDay(sec: number): string {
  return new Date(sec * 1000).toISOString().slice(0, 10);
}

/**
 * 라이브 값을 어디에 쓸지 판정한다. **이 함수가 "존재하지 않는 봉에 덧칠"을
 * 막는 유일한 관문이다.**
 *
 *  - `update` : `cur` 이 진행 중인 봉 — 그 봉의 종가/고저를 옮긴다.
 *  - `open`   : 마지막 서버 봉 뒤의 새 분봉 버킷에 실제 틱이 왔다 — 그 틱만으로 새 봉을 연다.
 *  - `skip`   : 진행 중 봉을 특정할 수 없다 — **아무것도 하지 않는다.**
 *
 * 근거 우선순위는 항상 서버가 먼저다:
 *   1순위 `cur.unsettled === true` — 게이트웨이 `daily-candles` 가 싣는 서버 권위
 *         표식(`DailyLiveBar.unsettled`). 실측(2026-08-03 16:27 KST, 000660):
 *         `{"date":"20260803", …, "unsettled":true}`, `unsettled_count:1`.
 *         로컬 시계로 "오늘인가"를 계산하면 휴장·시차·세션 경계에서 전 거래일
 *         봉을 덧칠한다.
 *   2순위 N9 분봉 `finality=forming` — MinuteRoller가 현재 분을 서버 권위로
 *         내보낸다. `captureCoverage`는 별도 축이며 partial이어도 서버 행 위에서만
 *         틱을 갱신한다. `finality=final`인 행은 같은 버킷의 늦은 틱으로 덧칠하지 않는다.
 *   3순위 구버전 서버 호환 버킷 산술 — finality 필드가 없을 때만 마지막 서버 봉의
 *         위상을 사용한다. 다음 버킷은 실제 수신 틱만으로 새 봉을 연다.
 *
 * 어느 근거도 없으면 `skip` 이다. **없는 봉보다 틀린 봉이 나쁘다.**
 */
export type LiveBarPlan =
  | { kind: "update" }
  | { kind: "open"; time: number }
  | { kind: "skip" };

export function planLiveBar(
  cur: DeskCandle,
  timeframe: string,
  nowSec: number,
): LiveBarPlan {
  const minutes = chartIntervalMinutes(timeframe);
  if (minutes != null) {
    // 시각을 모르면(폴 폴백 입력) 버킷을 정할 수 없다 — 덧칠하지 않는다.
    if (!Number.isFinite(nowSec)) return { kind: "skip" };
    const bucketSec = minutes * 60;
    // 배치 접기와 같은 체결 epoch(없으면 수신 epoch)로 버킷을 정한다.
    const n = Math.floor((nowSec - cur.time) / bucketSec);
    if (!Number.isFinite(n)) return { kind: "skip" };
    // n<0 — 표본 시각(체결 시각 우선)이 마지막 봉보다 **앞 칸**에 속한다. 예: HTTP 가
    // 10:01 무거래 칸을 먼저 연 뒤 10:00:59 체결이 늦게 도착한 경우. 그 체결은 10:00
    // 칸의 것이므로 10:01 칸의 가격·무거래 표시를 바꾸지 않는다. 앞 칸은 공식 봉
    // 배열이 소유하므로 여기서 덧칠하지 않고 다음 서버 폴에 맡긴다.
    if (n < 0) return { kind: "skip" };
    if (cur.finality === "final" && n === 0) return { kind: "skip" };
    // n=0 — 틱이 마지막 봉과 같은 버킷이다(서버가 아직 안 굴렸거나 이 봉이
    // 진행 중). 그 봉을 갱신한다.
    if (n === 0) return { kind: "update" };
    // 실제로 받은 새 틱은 HTTP 폴을 기다리지 않고 보인다. 새 봉은 그 틱이 준
    // 값(`newLiveBar`)뿐이며 접속 전 구간의 OHLC 를 꾸미지 않는다.
    return { kind: "open", time: cur.time + n * bucketSec };
  }
  // 기간봉(D/W/M/Y)은 서버의 현재 기간 표식(unsettled === true)이 있을 때만 갱신한다.
  // 확정 봉(unsettled !== true)이나 provisional은 지난 기간 덧칠 허가가 아니므로 skip한다.
  // W/M/Y 거래량 보호는 mergeLiveSample에서 처리한다(D만 누적 거래량 교체, W/M/Y는 기존 volume 보존).
  if (
    (timeframe === "D" || timeframe === "W" || timeframe === "M" || timeframe === "Y") &&
    cur.unsettled === true
  ) {
    return { kind: "update" };
  }
  return { kind: "skip" };
}

/** 권위 봉 하나에 허용된 표본을 병합한다. 새 봉을 만드는 기능은 의도적으로 없다. */
export function mergeLiveSample(
  cur: DeskCandle,
  timeframe: string,
  gate: LiveSampleGate,
  sample: {
    price: number;
    high?: number;
    low?: number;
    accVolume?: number | null;
    tradeVolume?: number | null;
    /** 실제 체결 프레임의 체결 시각. 폴·저장값·호가 기반 가격 갱신에는 없다. */
    tradeTs?: number | null;
  },
): DeskCandle {
  const price = sample.price;
  const high = Number.isFinite(sample.high) ? Math.max(sample.high!, price) : price;
  const low = Number.isFinite(sample.low) ? Math.min(sample.low!, price) : price;
  const validDailyVolume =
    timeframe === "D" &&
    gate === "full" &&
    sample.accVolume != null &&
    Number.isFinite(sample.accVolume) &&
    sample.accVolume > 0;
  // 공급자가 연 0거래량 형성 행에 **실제 실시간 체결 프레임**(체결 시각·수량이 있는 틱)이 합쳐질
  // 때만 이 칸은 더 이상 무거래가 아니다. 폴·저장값·호가 기반 가격 갱신은 무거래 칸을 거래 칸으로
  // 바꾸지 않는다. 값(거래량)은 지어내지 않고 출처만 표시한다.
  const realTrade = sample.tradeTs != null && Number.isFinite(sample.tradeTs) &&
    sample.tradeVolume != null && Number.isFinite(sample.tradeVolume) && sample.tradeVolume > 0;
  const receivedIntoEmptyProviderMinute = realTrade && chartIntervalMinutes(timeframe) != null && cur.volume === 0 &&
    cur.origin !== "live" && cur.origin !== "socket_partial";
  return {
    ...cur,
    ...(receivedIntoEmptyProviderMinute ? { origin: "socket_partial" } : {}),
    high: Math.max(cur.high, high),
    low: Math.min(cur.low, low),
    close: price,
    // Only a newly opened live minute accumulates the received trade sizes.
    volume: validDailyVolume ? sample.accVolume! :
      chartIntervalMinutes(timeframe) != null && cur.origin === "live" && gate === "full" &&
      sample.tradeVolume != null && Number.isFinite(sample.tradeVolume) && sample.tradeVolume > 0
        ? cur.volume + sample.tradeVolume : cur.volume,
  };
}

/** 새 분봉 버킷의 실제 수신 배치 — 첫 가격·받은 범위·마지막 가격·체결량 합. */
export function newLiveBar(
  cur: DeskCandle,
  time: number,
  sample: { price: number; batchOpen?: number; high?: number; low?: number; tradeVolume?: number | null },
): DeskCandle {
  const high = Number.isFinite(sample.high) ? Math.max(sample.high!, sample.price) : sample.price;
  const low = Number.isFinite(sample.low) ? Math.min(sample.low!, sample.price) : sample.price;
  return {
    time, open: sample.batchOpen ?? sample.price, high, low, close: sample.price,
    volume: sample.tradeVolume != null && Number.isFinite(sample.tradeVolume) && sample.tradeVolume > 0 ? sample.tradeVolume : 0,
    finality: "forming", unsettled: true, origin: "live",
    tradingDate: cur.tradingDate, marketSession: cur.marketSession, displaySession: cur.displaySession,
    attribution: cur.attribution, evidenceState: "forming",
  };
}

/** 캡션 count/from/to/latest를 한 표시 배열에서만 산출한다. */
export function displayedCandleFacts(rows: DeskCandle[]): {
  count: number;
  from: number | null;
  to: number | null;
  latest: number | null;
} {
  const first = rows[0]?.time ?? null;
  const last = rows[rows.length - 1]?.time ?? null;
  return { count: rows.length, from: first, to: last, latest: last };
}
