import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import {
  KR_PRESENTATION,
  US_PRESENTATION,
  presentationForMarket,
} from "./presentation";

test("시장 표현 계약은 목업 없이 국장/미장 기능과 기본 세션을 고정한다", () => {
  assert.equal(presentationForMarket("kr"), KR_PRESENTATION);
  assert.equal(presentationForMarket("us"), US_PRESENTATION);
  assert.equal(KR_PRESENTATION.hasFlow, true);
  assert.equal(KR_PRESENTATION.defaultSession, "UN");
  assert.equal(US_PRESENTATION.hasFlow, false);
  assert.equal(US_PRESENTATION.defaultSession, "regular");
});

test("미장 탭은 거래일 순서의 네 세션이며 ET 시각 창을 표시한다", () => {
  assert.deepEqual(
    US_PRESENTATION.sessions.map((session) => session.id),
    ["daytime", "pre", "regular", "after"],
  );
  assert.match(US_PRESENTATION.sessions[0].axisLabel, /20:00~04:00 ET/);
  assert.match(US_PRESENTATION.sessions[2].axisLabel, /09:30~16:00 ET/);
});

test("원화 반올림 함수와 기본 locale 함수의 소수·음수·null 출력을 구분한다", async () => {
  const { formatKrwNumber, formatRoundedKrwNumber, nullableDeskNumber } = await import("@/lib/markets/shared/desk-format");
  const { krDeskLiveAdapter } = await import("./live/kr");
  const { usDeskLiveAdapter } = await import("./live/us");
  for (const value of [1.6, -1.6, -0.5, 1234.56]) {
    assert.equal(KR_PRESENTATION.price(value), `${formatKrwNumber(value)}원`);
    assert.equal(nullableDeskNumber(formatRoundedKrwNumber)(value), formatRoundedKrwNumber(value));
    assert.equal(US_PRESENTATION.price(value), value.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 }));
    assert.equal(krDeskLiveAdapter.rules.fmt.price(value), formatRoundedKrwNumber(value));
    assert.equal(krDeskLiveAdapter.rules.fmt.qty(value), formatRoundedKrwNumber(value));
    assert.equal(usDeskLiveAdapter.rules.fmt.price(value), value.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 }));
    assert.equal(usDeskLiveAdapter.rules.fmt.qty(value), value.toLocaleString("en-US"));
  }
  assert.equal(formatRoundedKrwNumber(1.6), "2");
  assert.equal(formatKrwNumber(1.6), "1.6");
  assert.equal(formatRoundedKrwNumber(-1.6), "-2");
  assert.equal(formatKrwNumber(-1.6), "-1.6");
  assert.equal(KR_PRESENTATION.price(null), "―");
  assert.equal(US_PRESENTATION.price(null), "―");
  assert.equal(nullableDeskNumber(formatRoundedKrwNumber)(null), "―");
});

test("미장 표시 문구는 거래소를 지어내지 않는다", async () => {
  const { usExchangeLabel } = await import("./presentation");
  assert.equal(usExchangeLabel("NYS"), "뉴욕증권거래소");
  assert.equal(usExchangeLabel("AMS"), "아멕스");
  assert.equal(usExchangeLabel(""), null);
  assert.equal(usExchangeLabel("XYZ"), null);
  assert.doesNotMatch(US_PRESENTATION.exchange, /NASDAQ/);
  assert.doesNotMatch(US_PRESENTATION.sessions[0].axisLabel, /NASDAQ/);
});
