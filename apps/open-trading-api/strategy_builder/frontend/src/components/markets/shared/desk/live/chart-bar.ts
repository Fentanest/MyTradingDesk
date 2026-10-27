/**
 * 차트 라이브 봉 판정 — **순수 규칙만** 담는다(React·차트 라이브러리 무관).
 *
 * 사용자 제보 3("2에서 변하는 가격이 차트에 반영되지 않는다")을 고치면서 생긴
 * 반대편 위험을 막는 곳이다: 반영을 켜면 이번엔 **이미 마감된 봉**에 현재가를
 * 덧칠하게 된다. 그래서 "어느 봉이 진행 중인가"를 여기 한 곳에서만 정하고,
 * 캔버스 갱신 경로와 헤더 시/고/저/종 readout 이 **같은 함수**를 쓴다.
 */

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
 * - `off`: 국장 D/W/M/Y와 미장 W/M/Y. 공식 봉은 서버 응답만 바꾼다.
 * - `official_regular_daily`: 미장 D. 정규장 축 표본만 OHLCV를 갱신한다.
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
  const m = /^(\d+)m$/.exec(timeframe);
  return m ? Number(m[1]) : null;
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
 *  - `blocked_missing_authority`: 다음 분봉 버킷이지만 HTTP 권위 봉이 아직 없다.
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
 *         위상을 사용한다. 다음 버킷을 클라이언트가 새로 여는 금지는 그대로다.
 *
 * 어느 근거도 없으면 `skip` 이다. **없는 봉보다 틀린 봉이 나쁘다.**
 */
export type LiveBarPlan =
  | { kind: "update" }
  | { kind: "blocked_missing_authority"; expectedBucket: number }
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
    // 서버 분봉 ts 와 스트림 recv_ts 는 같은 epoch 기준이다(실측 2026-08-03:
    // 봉 ts 1785741960 = 16:26 KST, 틱 recv_ts 1785742036203ms = 16:27:16 KST).
    const n = Math.floor((nowSec - cur.time) / bucketSec);
    if (!Number.isFinite(n)) return { kind: "skip" };
    if (cur.finality === "forming") return { kind: "update" };
    if (cur.finality === "final" && n <= 0) return { kind: "skip" };
    // n<=0 — 틱이 마지막 봉과 같은 버킷이다(서버가 아직 안 굴렸거나 이 봉이
    // 진행 중). 그 봉을 갱신한다.
    if (n <= 0) return { kind: "update" };
    // 접속 이후 틱 한 건으로 새 봉을 열면 세션 개시부터의 OHLCV가 아니다. 기존
    // HTTP 폴이 같은 버킷의 권위 봉을 줄 때까지 상태만 통지한다(추가 호출 0).
    return {
      kind: "blocked_missing_authority",
      expectedBucket: cur.time + n * bucketSec,
    };
  }
  // 공식 일봉만 서버의 현재 기간 표식(unsettled)이 있을 때 갱신한다.
  // provisional은 확정 대기 안내일 뿐, 지난 거래일 덧칠 허가가 아니다. W/M/Y는 기간 전체의
  // 공식 집계를 틱 한 건으로 바꿀 수 없으므로 서버 폴만이 갱신한다.
  if (timeframe === "D" && cur.unsettled === true) return { kind: "update" };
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
  return {
    ...cur,
    high: Math.max(cur.high, high),
    low: Math.min(cur.low, low),
    close: price,
    volume: validDailyVolume ? sample.accVolume! : cur.volume,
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

/** A7 상태 소유자가 쓰는 버킷 키. 종목·주기가 바뀌어도 서로 해제하지 않는다. */
export function candleAuthorityBlockKey(
  code: string,
  timeframe: string,
  expectedBucket: number,
): string {
  return `${code}|${timeframe}|${expectedBucket}`;
}

/** 같은 버킷 degraded 통지는 최초 1회만 허용한다. */
export function registerCandleAuthorityBlock(blocked: Set<string>, key: string): boolean {
  if (blocked.has(key)) return false;
  blocked.add(key);
  return true;
}

/**
 * HTTP 권위 배열이 같은 버킷을 실제로 실었을 때만 block을 해제한다.
 * 반환값은 아직 남아 있는 첫 버킷이며, null이면 이 종목·주기는 복구됐다.
 */
export function reconcileCandleAuthorityBlocks(
  blocked: Set<string>,
  code: string,
  timeframe: string,
  receivedTimes: ReadonlySet<number>,
): number | null {
  const prefix = `${code}|${timeframe}|`;
  let pending: number | null = null;
  for (const key of blocked) {
    if (!key.startsWith(prefix)) continue;
    const expected = Number(key.slice(prefix.length));
    if (receivedTimes.has(expected)) blocked.delete(key);
    else if (pending == null) pending = expected;
  }
  return pending;
}
