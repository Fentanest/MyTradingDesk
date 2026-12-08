import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { LsMarketStatus, LsMarketStatusResponse } from "@/lib/api/market";
import { MarketStatusBanner } from "./MarketStatusBanner";
import {
  applyMarketStatusPoll,
  MARKET_STATUS_DETAIL_WAITING,
  marketStatusDetailLabelFor,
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

type Confirmation = {
  state: string;
  measured: boolean;
  reason: string;
  registration_ack_at?: number;
  registration_revision?: number;
  socket?: { connected?: boolean; generation?: number; business_date?: string };
};

function confirmed(): Confirmation {
  return { state: "confirmed", measured: true, reason: "market_operation_frame_on_live_socket" };
}

function unconfirmed(reason: string): Confirmation {
  return { state: "unconfirmed", measured: false, reason };
}

// KIS OPSP0000 구독 ACK 도착, 운영 프레임은 아직 없음 — 정상 대기 상태.
function ackedWaiting(): Confirmation {
  return {
    state: "unconfirmed",
    measured: false,
    reason: "waiting_for_market_operation_frame",
    registration_ack_at: 1_700_000_000_000,
    registration_revision: 5,
    socket: { connected: true, generation: 1, business_date: "20261207" },
  };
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

// MKO0 OPSP0000 ACK만 도착한 정상 대기 상태 — 상단 칩은 숨고 상세에만 대기 문구.
const ACKED_WAITING = response({
  "krx:kospi": ackedWaiting(),
  "krx:kosdaq": ackedWaiting(),
  "nxt:kospi": ackedWaiting(),
  "nxt:kosdaq": ackedWaiting(),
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

test("장운영 배너가 시간대별로 미확인→ACK 대기→경보를 깜빡임 없이 바꾼다", () => {
  const timeline: string[] = [];
  const details: Array<string | null> = [];
  let status = FIRST_LOAD;

  const step = (res: LsMarketStatusResponse | null) => {
    const before = status;
    status = applyMarketStatusPoll(status, res);
    timeline.push(bannerHtml(status, "J"));
    details.push(marketStatusDetailLabelFor(status, "J"));
    return status === before;
  };

  // 초기(첫 응답 전) — 초기 마운트 깜빡임 방지.
  timeline.push(bannerHtml(status, "J"));
  details.push(marketStatusDetailLabelFor(status, "J"));
  assert.equal(timeline[0], "");
  assert.equal(details[0], null);

  // tick 1: 재기동 직후 장운영 프레임 미수신 — ACK 없음(registration_ack_at=0).
  step(UNVERIFIED_WINDOW);
  assert.match(timeline[1], new RegExp(UNVERIFIED));
  assert.match(timeline[1], /data-testid="market-status-unverified"/);
  assert.match(timeline[1], /whitespace-nowrap/);
  assert.equal(details[1], null);

  // tick 2~4: 배경 갱신 2회(의미 동일) + 일시 fetch 실패 1회 — 미확인 유지.
  assert.equal(step(UNVERIFIED_WINDOW), true, "동일 폴은 이전 스냅샷 참조를 유지해야 한다");
  assert.equal(step(UNVERIFIED_WINDOW), true);
  assert.equal(step(null), true, "일시 실패는 직전 상태를 덮지 않는다");

  // tick 5: KIS OPSP0000 ACK 도착 + 운영 프레임 대기 → 상단 칩 숨김, 상세 대기 문구.
  step(ACKED_WAITING);
  assert.equal(timeline[5], "");
  assert.equal(details[5], MARKET_STATUS_DETAIL_WAITING);

  // tick 6~8: ACK 상태에서 배경 갱신 2회 + 일시 실패 1회에도 깜빡임 0회.
  assert.equal(step(ACKED_WAITING), true, "의미 동일 ACK 폴은 이전 스냅샷 참조를 유지해야 한다");
  assert.equal(step(ACKED_WAITING), true);
  assert.equal(step(null), true);

  // tick 9~11: 서킷브레이커 경보 수신 + 배경 갱신 2회.
  step(ALERTING);
  step(ALERTING);
  assert.equal(step(null), true);

  // 미확인 구간(1~4) 내내 표기가 유지되고 중간에 사라지지 않는다.
  for (let i = 1; i <= 4; i += 1) {
    assert.match(timeline[i], new RegExp(UNVERIFIED), `tick ${i} lost the unverified chip`);
    assert.equal(details[i], null, `tick ${i} showed a detail label while unverified`);
  }
  // ACK 대기 구간(5~8)은 상단 배너가 비고 상세에만 대기 문구가 남는다.
  for (let i = 5; i <= 8; i += 1) {
    assert.equal(timeline[i], "", `tick ${i} flashed a chip after the ACK`);
    assert.equal(details[i], MARKET_STATUS_DETAIL_WAITING, `tick ${i} lost the detail wait label`);
  }
  // 경보 구간(9~11)은 기존 배너 문구를 유지하고 미확인으로 되돌아가지 않는다.
  for (let i = 9; i <= 11; i += 1) {
    assert.match(timeline[i], /코스피 써킷브레이커/, `tick ${i} lost the circuit chip`);
    assert.doesNotMatch(timeline[i], new RegExp(UNVERIFIED), `tick ${i} re-showed the unverified chip`);
    assert.equal(details[i], null, `tick ${i} showed the wait label during an alarm`);
  }

  // tick 12: ACK 증거가 사라지는 각 실패 유형이 다시 상단 미확인을 표시한다.
  const failureCases: Array<[string, LsMarketStatusResponse]> = [
    [
      "등록 거절",
      response({
        "krx:kospi": { ...unconfirmed("registration_refused:OPSP0008"), registration_revision: 5 },
        "krx:kosdaq": { ...unconfirmed("registration_refused:OPSP0008"), registration_revision: 5 },
        "nxt:kospi": ackedWaiting(),
        "nxt:kosdaq": ackedWaiting(),
      }),
    ],
    [
      "소켓 끊김",
      response({
        "krx:kospi": { ...ackedWaiting(), socket: { connected: false, generation: 1, business_date: "20261207" } },
        "krx:kosdaq": { ...ackedWaiting(), socket: { connected: false, generation: 1, business_date: "20261207" } },
        "nxt:kospi": ackedWaiting(),
        "nxt:kosdaq": ackedWaiting(),
      }),
    ],
    [
      "대표 미선정",
      response({
        "krx:kospi": unconfirmed("master_representative_unavailable"),
        "krx:kosdaq": unconfirmed("master_representative_unavailable"),
        "nxt:kospi": ackedWaiting(),
        "nxt:kosdaq": ackedWaiting(),
      }),
    ],
    [
      "재기동 미확인",
      response({
        "krx:kospi": unconfirmed("market_status_restart_unverified"),
        "krx:kosdaq": unconfirmed("market_status_unverified"),
        "nxt:kospi": ackedWaiting(),
        "nxt:kosdaq": ackedWaiting(),
      }),
    ],
  ];
  for (const [label, res] of failureCases) {
    const failed = applyMarketStatusPoll(status, res);
    assert.match(bannerHtml(failed, "J"), new RegExp(UNVERIFIED), `${label} must re-show the unverified chip`);
    assert.equal(marketStatusDetailLabelFor(failed, "J"), null, `${label} must not show the wait label`);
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

test("세션별 축이 격리된다 — J ACK 대기와 NX ACK 누락을 섞지 않는다", () => {
  const krxOnly = response({
    "krx:kospi": ackedWaiting(),
    "krx:kosdaq": ackedWaiting(),
    "nxt:kospi": { ...ackedWaiting(), registration_ack_at: 0, registration_revision: 0 },
    "nxt:kosdaq": unconfirmed("master_representative_unavailable"),
  });
  const partial = applyMarketStatusPoll(FIRST_LOAD, krxOnly);
  assert.equal(bannerHtml(partial, "J"), "");
  assert.equal(marketStatusDetailLabelFor(partial, "J"), MARKET_STATUS_DETAIL_WAITING);
  assert.match(bannerHtml(partial, "NX"), new RegExp(UNVERIFIED));
  assert.match(bannerHtml(partial, "UN"), new RegExp(UNVERIFIED));
  assert.match(bannerHtml(partial, null), new RegExp(UNVERIFIED));
  assert.equal(marketStatusDetailLabelFor(partial, "NX"), null);
  assert.equal(marketStatusDetailLabelFor(partial, "UN"), null);

  const full = applyMarketStatusPoll(partial, ACKED_WAITING);
  assert.notEqual(full, partial, "NX ACK 도착은 새 스냅샷이어야 한다");
  assert.equal(bannerHtml(full, "J"), "");
  assert.equal(bannerHtml(full, "NX"), "");
  assert.equal(bannerHtml(full, "UN"), "");
  assert.equal(marketStatusDetailLabelFor(full, "UN"), MARKET_STATUS_DETAIL_WAITING);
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

  // ACK 증거(소켓 연결·등록 ACK·revision)도 의미 동일 비교에 포함한다.
  const acked = applyMarketStatusPoll(FIRST_LOAD, ACKED_WAITING);
  assert.equal(sameMarketStatus(acked, applyMarketStatusPoll(acked, ACKED_WAITING)), true);
  const droppedAck = response({
    "krx:kospi": { ...ackedWaiting(), registration_ack_at: 0 },
    "krx:kosdaq": ackedWaiting(),
    "nxt:kospi": ackedWaiting(),
    "nxt:kosdaq": ackedWaiting(),
  });
  assert.equal(sameMarketStatus(acked, applyMarketStatusPoll(acked, droppedAck)), false);
});
