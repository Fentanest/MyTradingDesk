import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { LsMarketStatus, LsMarketStatusResponse } from "@/lib/api/market";
import { MarketStatusBanner } from "./MarketStatusBanner";
import {
  applyMarketStatusPoll,
  marketStatusUnverifiedFor,
  sameMarketStatus,
  type MarketStatusSnapshot,
} from "./useMarketRealtimeAlerts";

const UNVERIFIED = "재기동 직후 미확인";
const FIRST_LOAD: MarketStatusSnapshot = {
  loaded: false,
  alerts: [],
  entrySafety: undefined,
  queryFailed: false,
};

type Confirmation = { state: string; measured: boolean; reason: string };

function confirmed(): Confirmation {
  return { state: "confirmed", measured: true, reason: "market_operation_frame_on_live_socket" };
}

function unconfirmed(reason: string): Confirmation {
  return { state: "unconfirmed", measured: false, reason };
}

function alertRow(market: string, kind: "circuit" | "sidecar"): LsMarketStatus {
  return {
    market,
    axis: "krx",
    jstatus: "",
    sidecar: kind === "sidecar" ? "on" : "off",
    circuit: kind === "circuit" ? "on" : "off",
    recv_ts: 0,
  };
}

function response(
  markets: Record<string, Confirmation>,
  alerts: LsMarketStatus[] = [],
  queryFailed = false,
): LsMarketStatusResponse {
  return {
    source: "redis",
    markets: alerts,
    entry_safety: {
      provider: "kis",
      connected: true,
      business_date: "20261207",
      markets,
    },
    entry_safety_query_failed: queryFailed,
  };
}

const UNVERIFIED_WINDOW = response({
  "krx:kospi": unconfirmed("waiting_for_market_operation_frame"),
  "krx:kosdaq": unconfirmed("market_status_restart_unverified"),
  "nxt:kospi": unconfirmed("waiting_for_market_operation_frame"),
  "nxt:kosdaq": unconfirmed("waiting_for_market_operation_frame"),
});

const OBSERVED = response({
  "krx:kospi": confirmed(),
  "krx:kosdaq": confirmed(),
  "nxt:kospi": confirmed(),
  "nxt:kosdaq": confirmed(),
});

const ALERTING = response(
  {
    "krx:kospi": confirmed(),
    "krx:kosdaq": confirmed(),
    "nxt:kospi": confirmed(),
    "nxt:kosdaq": confirmed(),
  },
  [alertRow("kospi", "circuit")],
);

function bannerHtml(status: MarketStatusSnapshot, session: string | null | undefined): string {
  return renderToStaticMarkup(
    createElement(MarketStatusBanner, {
      alerts: status.alerts,
      unverified: marketStatusUnverifiedFor(status, session),
    }),
  );
}

test("장운영 배너가 시간대별로 미확인→관측→경보를 깜빡임 없이 바꾼다", () => {
  const timeline: string[] = [];
  let status = FIRST_LOAD;

  const step = (res: LsMarketStatusResponse | null) => {
    const before = status;
    status = applyMarketStatusPoll(status, res);
    timeline.push(bannerHtml(status, "J"));
    return status === before;
  };

  // 초기(첫 응답 전) — 초기 마운트 깜빡임 방지.
  timeline.push(bannerHtml(status, "J"));
  assert.equal(timeline[0], "");

  // 1차 응답: 재기동 직후 장운영 프레임 미수신.
  step(UNVERIFIED_WINDOW);
  assert.match(timeline[1], new RegExp(UNVERIFIED));
  assert.match(timeline[1], /data-testid="market-status-unverified"/);
  assert.match(timeline[1], /whitespace-nowrap/);

  // 배경 갱신 2회(의미 동일) + 일시 fetch 실패 1회.
  assert.equal(step(UNVERIFIED_WINDOW), true, "동일 폴은 이전 스냅샷 참조를 유지해야 한다");
  assert.equal(step(UNVERIFIED_WINDOW), true);
  assert.equal(step(null), true, "일시 실패는 직전 상태를 덮지 않는다");

  // 관측 도착 즉시 미확인 표기가 사라진다.
  step(OBSERVED);
  assert.equal(timeline[5], "");

  // 관측 후 배경 갱신 2회 + 일시 실패 1회에도 깜빡임 0회.
  assert.equal(step(OBSERVED), true);
  assert.equal(step(OBSERVED), true);
  assert.equal(step(null), true);

  // 서킷브레이커 발동과 배경 갱신 2회.
  step(ALERTING);
  step(ALERTING);
  assert.equal(step(null), true);

  // 미확인 구간(1~4) 내내 표기가 유지되고 중간에 사라지지 않는다.
  for (let i = 1; i <= 4; i += 1) {
    assert.match(timeline[i], new RegExp(UNVERIFIED), `tick ${i} lost the unverified chip`);
  }
  // 관측 구간(5~8)은 경보가 없어 배너다 비어 있다.
  for (let i = 5; i <= 8; i += 1) {
    assert.equal(timeline[i], "", `tick ${i} flashed content after observation`);
  }
  // 경보 구간(9~11)은 기존 배너 문구를 유지하고 미확인으로 되돌아가지 않는다.
  for (let i = 9; i <= 11; i += 1) {
    assert.match(timeline[i], /코스피 써킷브레이커/, `tick ${i} lost the circuit chip`);
    assert.doesNotMatch(timeline[i], new RegExp(UNVERIFIED), `tick ${i} re-showed the unverified chip`);
  }
});

test("휴장(business_date_unconfirmed)에는 거짓 미확인을 표시하지 않는다", () => {
  const holiday = response({
    "krx:kospi": unconfirmed("business_date_unconfirmed"),
    "krx:kosdaq": unconfirmed("business_date_unconfirmed"),
    "nxt:kospi": unconfirmed("business_date_unconfirmed"),
    "nxt:kosdaq": unconfirmed("business_date_unconfirmed"),
  });
  const status = applyMarketStatusPoll(FIRST_LOAD, holiday);
  assert.equal(bannerHtml(status, "J"), "");
  assert.equal(bannerHtml(status, "NX"), "");
  assert.equal(bannerHtml(status, "UN"), "");
  assert.equal(bannerHtml(status, null), "");
});

test("세션별 축이 격리된다 — J 확정과 NX 미확인을 섞지 않는다", () => {
  const krxOnly = response({
    "krx:kospi": confirmed(),
    "krx:kosdaq": confirmed(),
    "nxt:kospi": unconfirmed("waiting_for_market_operation_frame"),
    "nxt:kosdaq": unconfirmed("market_status_restart_unverified"),
  });
  const partial = applyMarketStatusPoll(FIRST_LOAD, krxOnly);
  assert.equal(bannerHtml(partial, "J"), "");
  assert.match(bannerHtml(partial, "NX"), new RegExp(UNVERIFIED));
  assert.match(bannerHtml(partial, "UN"), new RegExp(UNVERIFIED));
  assert.match(bannerHtml(partial, null), new RegExp(UNVERIFIED));

  const full = applyMarketStatusPoll(partial, OBSERVED);
  assert.notEqual(full, partial, "NX 확정은 새 스냅샷이어야 한다");
  assert.equal(bannerHtml(full, "J"), "");
  assert.equal(bannerHtml(full, "NX"), "");
  assert.equal(bannerHtml(full, "UN"), "");
});

test("조회 실패와 의미 동일 비교", () => {
  const failed = response({}, [], true);
  const status = applyMarketStatusPoll(FIRST_LOAD, failed);
  assert.equal(bannerHtml(status, "J").includes(UNVERIFIED), true);

  const first = applyMarketStatusPoll(FIRST_LOAD, OBSERVED);
  const second = applyMarketStatusPoll(first, response({
    "krx:kospi": confirmed(),
    "krx:kosdaq": confirmed(),
    "nxt:kospi": confirmed(),
    "nxt:kosdaq": confirmed(),
  }));
  assert.equal(second, first);
  assert.equal(sameMarketStatus(first, second), true);
  assert.equal(sameMarketStatus(first, applyMarketStatusPoll(first, failed)), false);
});
