/**
 * 서버 권위 당일 봉 조립 회귀.
 * 결론: 브라우저 날짜와 첫 틱은 새 봉을 만들 수 없고, 공식 기간봉 overlay 정책은
 * 시장별로 명시돼야 한다. 기각: 로컬 `today`/N개 일봉 재집계/첫 틱 시드.
 */

import assert from "node:assert/strict";
import test from "node:test";
import type { DeskCandle } from "../types";
import {
  candleAuthorityBlockKey,
  displayedCandleFacts,
  liveSampleGateForPolicy,
  mergeLiveSample,
  planLiveBar,
  reconcileCandleAuthorityBlocks,
  registerCandleAuthorityBlock,
} from "./chart-bar";

const bar = (overrides: Partial<DeskCandle> = {}): DeskCandle => ({
  time: Date.parse("2026-09-03T00:00:00Z") / 1000,
  open: 100,
  high: 110,
  low: 90,
  close: 105,
  volume: 1_000,
  ...overrides,
});

test("A1: 고정 시각 2026-09-03T15:33Z에도 서버 9/3 일봉만 갱신한다", () => {
  const now = Date.parse("2026-09-03T15:33:00Z") / 1000;
  assert.deepEqual(planLiveBar(bar({ unsettled: true }), "D", now), { kind: "update" });
  assert.deepEqual(planLiveBar(bar({ unsettled: false }), "D", now), { kind: "skip" });
});

test("A2: 미장 D는 regular만 갱신하고 KR 기간봉과 US W/M/Y는 끈다", () => {
  assert.equal(liveSampleGateForPolicy("official_regular_daily", null, "regular"), "full");
  for (const axis of ["daytime", "premarket", "after", null] as const) {
    assert.equal(liveSampleGateForPolicy("official_regular_daily", null, axis), "drop");
  }
  for (const axis of ["J", "NX", "UN", "regular"] as const) {
    assert.equal(liveSampleGateForPolicy("off", null, axis), "drop");
  }
});

test("A2: D의 유효 정규장 누적 거래량만 교체하고 W/M/Y는 보존한다", () => {
  const sample = { price: 112, high: 114, low: 101, accVolume: 2_000 };
  assert.equal(mergeLiveSample(bar(), "D", "full", sample).volume, 2_000);
  assert.equal(mergeLiveSample(bar(), "D", "price-only", sample).volume, 1_000);
  for (const period of ["W", "M", "Y"]) {
    assert.equal(mergeLiveSample(bar(), period, "full", sample).volume, 1_000);
  }
});

test("A7: 오래된 present 분봉 뒤 첫 틱은 append 대신 동일 버킷 block을 반환한다", () => {
  const cur = bar({ time: 1_000 });
  assert.deepEqual(planLiveBar(cur, "1m", 1_061), {
    kind: "blocked_missing_authority",
    expectedBucket: 1_060,
  });
  assert.deepEqual(planLiveBar(cur, "1m", 1_119), {
    kind: "blocked_missing_authority",
    expectedBucket: 1_060,
  });
});

test("N9-1: 서버 forming 분봉만 갱신하고 finality와 coverage를 섞지 않는다", () => {
  const forming = bar({ time: 1_060, finality: "forming", captureCoverage: "partial" });
  assert.deepEqual(planLiveBar(forming, "1m", 1_075), { kind: "update" });
  assert.equal(forming.captureCoverage, "partial", "forming이라고 partial을 complete로 바꾸면 안 된다");

  const closed = bar({ time: 1_060, finality: "final", captureCoverage: "complete" });
  assert.deepEqual(planLiveBar(closed, "1m", 1_075), { kind: "skip" });
  assert.deepEqual(planLiveBar(closed, "1m", 1_121), {
    kind: "blocked_missing_authority",
    expectedBucket: 1_120,
  });
});

test("A7: degraded는 버킷당 1회이며 같은 HTTP 권위 봉 뒤에만 복구한다", () => {
  const blocked = new Set<string>();
  const key = candleAuthorityBlockKey("005930", "1m", 1_060);
  assert.equal(registerCandleAuthorityBlock(blocked, key), true);
  assert.equal(registerCandleAuthorityBlock(blocked, key), false);
  assert.equal(blocked.size, 1, "degraded 통지는 한 번뿐이다");

  assert.equal(
    reconcileCandleAuthorityBlocks(blocked, "005930", "1m", new Set([1_000])),
    1_060,
  );
  assert.equal(blocked.size, 1, "다른 버킷 응답으로 해제하면 안 된다");
  assert.equal(
    reconcileCandleAuthorityBlocks(blocked, "005930", "1m", new Set([1_060])),
    null,
  );
  assert.equal(blocked.size, 0, "동일 버킷 권위 봉 수신 후 복구한다");
});

test("A5: caption 네 사실은 한 표시 배열만 읽는다", () => {
  const rows = [bar({ time: 10 }), bar({ time: 20 }), bar({ time: 30 })];
  assert.deepEqual(displayedCandleFacts(rows), {
    count: 3,
    from: 10,
    to: 30,
    latest: 30,
  });
});
