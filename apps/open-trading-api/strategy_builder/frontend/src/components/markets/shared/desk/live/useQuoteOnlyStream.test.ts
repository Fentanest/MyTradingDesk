import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import type { SessionAuthority } from "@/lib/api/session-authority";
import type { DeskLiveAxis, DeskLiveQuoteFrame, DeskLiveQuoteSnapshot } from "./types";
import { createTapeReducer } from "./stream";
import { readFileSync } from "node:fs";
import {
  createQuoteOnlyStore,
  expectedQuoteAxis,
  framesForApprovedAxis,
  quoteAxisContext,
  quoteBootstrapAxisState,
  quoteLiveAxisState,
  quoteStreamAxis,
} from "./useQuoteOnlyStream";

const generation = "a".repeat(64);

function authority(
  state: "open" | "closed",
  activeSession: SessionAuthority["active_session"],
): SessionAuthority {
  return {
    schema_version: 1,
    market: "us",
    exchange: "NAS",
    state,
    reason: state === "open" ? "session_open" : "calendar_closed",
    as_of: 1,
    valid_until: 30,
    active_session: activeSession,
    trading_date: "2026-09-21",
    session_start_ts: state === "open" ? 1 : null,
    calendar_state: state === "open" ? "confirmed_open" : "confirmed_closed",
    basis: "confirmed",
    slot_generation: generation,
    calendar_generation: generation,
    authority_generation: generation,
  };
}

function frame(
  code: string,
  price: number,
  axis: DeskLiveAxis,
  overrides: Partial<DeskLiveQuoteFrame> = {},
): DeskLiveQuoteFrame {
  return {
    code,
    price,
    change: 1,
    changeRate: 0.1,
    tradeVolume: 2,
    accVolume: 10,
    open: price - 1,
    high: price,
    low: price - 2,
    strength: 101,
    tradeTime: "10:00:00",
    ts: 1_000,
    axis,
    tradeTs: 1,
    tradingDate: "2026-09-21",
    priceBasis: null,
    ...overrides,
  };
}

test("국장·미장 세션 토큰을 프레임 자기서술 축으로 정규화한다", () => {
  assert.equal(expectedQuoteAxis("kr", "UN"), "UN");
  assert.equal(expectedQuoteAxis("kr", "regular"), null);
  assert.equal(expectedQuoteAxis("us", "pre"), "premarket");
  assert.equal(expectedQuoteAxis("us", "after"), "after");
  assert.equal(expectedQuoteAxis("us", "closed"), null);
});

test("상태 승인 helper는 국장 null을 기존 동작으로, 미장만 서버 권위로 둔다", () => {
  assert.equal(quoteBootstrapAxisState({ axis: "UN", state: null, tradingDate: null }), "open");
  assert.equal(quoteBootstrapAxisState({ axis: "regular", state: "closed", tradingDate: "2026-12-04" }), "closed");
  assert.equal(quoteLiveAxisState({ axis: "UN", state: null, tradingDate: null }, "closed"), "closed");
  assert.equal(quoteLiveAxisState({ axis: "regular", state: "closed", tradingDate: "2026-12-04" }, "open"), "closed");
  assert.equal(quoteLiveAxisState({ axis: "premarket", state: "open", tradingDate: "2026-12-04" }, "closed"), "open");
  const source = readFileSync(new URL("./useQuoteOnlyStream.ts", import.meta.url), "utf8");
  assert.match(source, /quoteBootstrapAxisState\(quoteContext\)/);
  assert.match(source, /quoteLiveAxisState\(quoteContext, inferredAxisState\)/);
  assert.doesNotMatch(source, /market === "us" \? "open" : inferredAxisState/);
});

test("closed US live frame cannot displace daily_close; KR keeps its inferred state", () => {
  const daily: DeskLiveQuoteSnapshot = {
    kind: "snapshot", code: "AAPL", price: 200, change: null, changeRate: null,
    open: null, high: null, low: null, volume: null, strength: null, tradeTime: "", ts: 0,
    axis: "regular", tradingDate: "2026-12-04", source: "daily_close",
    priceDate: "2026-12-04", quotedAt: null, observedAt: null, staleReason: "", durableAt: null,
    requestedAxis: "regular", requestedAxisOpen: false, requestedAxisDate: "2026-12-04",
  };
  const us = createQuoteOnlyStore();
  const usKey = "us:regular:closed:2026-12-04:AAPL";
  us.reset(usKey);
  us.applySnapshots([daily], "regular", "closed", usKey);
  const usTick = frame("AAPL", 205, "regular", { tradingDate: "2026-12-04" });
  assert.equal(us.apply([usTick], "regular", quoteLiveAxisState({ axis: "regular", state: "closed", tradingDate: "2026-12-04" }, "open"), 2).length, 0);
  assert.equal(us.getSnapshot().byCode.AAPL.price, 200);

  const kr = createQuoteOnlyStore();
  const krKey = "kr:UN:open::005930";
  kr.reset(krKey);
  const krDaily: DeskLiveQuoteSnapshot = {
    ...daily, code: "005930", axis: "UN", requestedAxis: "UN",
  };
  kr.applySnapshots([krDaily], "UN", "open", krKey);
  const krTick = frame("005930", 71_000, "UN", { tradingDate: "2026-12-04" });
  assert.equal(kr.apply([krTick], "UN", quoteLiveAxisState({ axis: "UN", state: null, tradingDate: null }, "open"), 2).length, 1);
  assert.equal(kr.getSnapshot().byCode["005930"].price, 71_000);
});

test("미장 live 승인은 서버 권위 open만, 국장은 선택 축 그대로다", () => {
  assert.equal(quoteStreamAxis("us", { axis: "premarket", state: "open", tradingDate: "2026-12-01" }), "premarket");
  assert.equal(quoteStreamAxis("us", { axis: "regular", state: "closed", tradingDate: "2026-12-01" }), null);
  assert.equal(quoteStreamAxis("us", { axis: null, state: null, tradingDate: null }), null);
  assert.equal(quoteStreamAxis("kr", { axis: "UN", state: null, tradingDate: null }), "UN");
  assert.deepEqual(
    framesForApprovedAxis([
      frame("AAPL", 1, "premarket"),
      frame("AAPL", 2, "regular"),
      frame("AAPL", 3, "unknown" as DeskLiveAxis),
    ], "premarket").map((item) => item.price),
    [1],
  );
});

test("미장 서버 권위는 열린 축을 따르고 휴장에는 표시용 정규장 종가 축만 연다", () => {
  assert.deepEqual(quoteAxisContext("us", "", authority("open", "premarket")), {
    axis: "premarket",
    state: "open",
    tradingDate: "2026-09-21",
  });
  assert.deepEqual(quoteAxisContext("us", "", authority("closed", null)), {
    axis: "regular",
    state: "closed",
    tradingDate: "2026-09-21",
  });
  assert.deepEqual(quoteAxisContext("us", "", undefined), {
    axis: null,
    state: null,
    tradingDate: null,
  });
});

test("quote-only store는 현재 세션과 정확히 같은 양수 가격만 반영한다", () => {
  const store = createQuoteOnlyStore();
  store.reset("kr:UN:000660,005930");

  const accepted = store.apply(
    [
      frame("005930", 80_000, "UN"),
      frame("000660", 210_000, "J"),
      frame("035420", 0, "UN"),
    ],
    "UN",
    "open",
    1234,
  );

  assert.deepEqual(accepted.map((item) => item.code), ["005930"]);
  assert.equal(store.getSnapshot().byCode["005930"].price, 80_000);
  assert.equal(store.getSnapshot().byCode["000660"], undefined);
  assert.equal(store.getSnapshot().lastFrameAt, 1234);
});

test("같은 초의 후속 체결은 store 최신가와 테이프 원문 순서를 모두 갱신한다", () => {
  const store = createQuoteOnlyStore();
  store.reset("kr:UN:005930");
  const sameSecond = [
    frame("005930", 72_000, "UN", { tradeTime: "10:00:00", ts: 1_000 }),
    frame("005930", 72_100, "UN", { tradeTime: "10:00:00", ts: 1_001 }),
  ];
  assert.deepEqual(
    store.apply(sameSecond, "UN", "open", 2).map((item) => item.price),
    [72_000, 72_100],
  );
  assert.equal(store.getSnapshot().byCode["005930"].price, 72_100);

  const tape = createTapeReducer();
  for (const item of sameSecond) {
    tape.push({ price: item.price, qty: item.tradeVolume, tradeTime: item.tradeTime });
  }
  assert.deepEqual(tape.rows().map((item) => item.px), [72_100, 72_000]);
});

test("같은 초·같은 가격의 별도 체결도 중복 제거하지 않고 테이프에 두 건 보존한다", () => {
  const store = createQuoteOnlyStore();
  store.reset("kr:UN:005930");
  const duplicates = [
    frame("005930", 72_000, "UN", { tradeTime: "10:00:00", tradeVolume: 2, ts: 1_000 }),
    frame("005930", 72_000, "UN", { tradeTime: "10:00:00", tradeVolume: 3, ts: 1_001 }),
  ];
  assert.equal(store.apply(duplicates, "UN", "open", 2).length, 2);
  const tape = createTapeReducer();
  for (const item of duplicates) {
    tape.push({ price: item.price, qty: item.tradeVolume, tradeTime: item.tradeTime });
  }
  assert.deepEqual(tape.rows().map((item) => item.qty), [3, 2]);
});

// store.error 는 정식 조회 실패 전용이다(연결 끊김은 onDown → 시세 상태, 643a06fa). 2026-11-12 총괄 계약:
// 체결 프레임은 그 실패를 지우지 않고, 그 종목을 포함한 정식 조회 성공만 지운다.
test("정식 조회 실패는 마지막 정상 가격을 지우지 않고, 체결 프레임이 아니라 정식 조회 성공에서만 해제한다", () => {
  const store = createQuoteOnlyStore();
  store.reset("us:regular:open::AAPL");
  store.apply([frame("AAPL", 250, "regular")], "regular", "open", 1);
  store.fail("시세 조회 실패 — 마지막 저장값을 표시 중");
  assert.equal(store.getSnapshot().byCode.AAPL.price, 250);
  assert.deepEqual(store.getSnapshot().errorCodes, ["AAPL"]);

  store.apply([frame("AAPL", 251, "regular")], "regular", "open", 2);
  assert.equal(store.getSnapshot().byCode.AAPL.price, 251);
  assert.equal(store.getSnapshot().error, "시세 조회 실패 — 마지막 저장값을 표시 중");

  store.settleBootstrap("us:regular:open::AAPL", ["AAPL"]);
  assert.equal(store.getSnapshot().error, null);
  assert.deepEqual(store.getSnapshot().errorCodes, []);
});
