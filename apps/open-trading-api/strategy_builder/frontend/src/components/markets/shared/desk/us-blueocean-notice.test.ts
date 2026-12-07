import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import {
  BLUE_OCEAN_QUOTE_OUTAGE_END_ET_MIN,
  BLUE_OCEAN_QUOTE_OUTAGE_START_ET_MIN,
  BLUE_OCEAN_QUOTE_OUTAGE_SYMBOLS,
  usBlueOceanQuoteNotice,
} from "../us-blueocean-notice";

const at = (iso: string) => new Date(iso);

/** EST(2026-12-07 월) 기준 구간 안. */
const EST_INSIDE = at("2026-12-07T20:45:00-05:00");
/** EDT(2026-08-06 목) 기준 구간 안. */
const EDT_INSIDE = at("2026-08-06T20:45:00-04:00");

test("ET 경계 상수는 20:30(1230)~21:00(1260)이다", () => {
  assert.equal(BLUE_OCEAN_QUOTE_OUTAGE_START_ET_MIN, 1230);
  assert.equal(BLUE_OCEAN_QUOTE_OUTAGE_END_ET_MIN, 1260);
});

test("키움 seqid=72 대상 15종목은 모두 구간 안에서 안내를 받는다", () => {
  assert.deepEqual(
    [...BLUE_OCEAN_QUOTE_OUTAGE_SYMBOLS],
    ["SOXL", "SOXS", "KORU", "BABX", "SKUU", "SKDD", "ETHD", "SOLT", "XRPT", "SKHX", "YANG", "RAM", "RAMZ", "SNDU", "COIG"],
  );
  for (const symbol of BLUE_OCEAN_QUOTE_OUTAGE_SYMBOLS) {
    const notice = usBlueOceanQuoteNotice(symbol, EST_INSIDE);
    assert.ok(notice, `${symbol} 는 구간 안에서 안내가 있어야 한다`);
    assert.equal(notice.shortLabel, "블루오션 시세 미제공 구간 (20:30~21:00 ET)");
    assert.match(notice.detail, /seqid=72/);
  }
});

test("소문자·공백 입력은 정규화되고 비대상 종목은 침묵한다", () => {
  assert.ok(usBlueOceanQuoteNotice("  soxl  ", EST_INSIDE));
  for (const symbol of ["AAPL", "NVDA", "QQQ"]) {
    assert.equal(usBlueOceanQuoteNotice(symbol, EST_INSIDE), null, `${symbol} 는 대상이 아니다`);
  }
});

test("EST(2026-12-07 월) 경계: 20:29:59 null / 20:30:00 표시 / 20:59:59 표시 / 21:00:00 null", () => {
  assert.equal(usBlueOceanQuoteNotice("SOXL", at("2026-12-07T20:29:59-05:00")), null);
  assert.ok(usBlueOceanQuoteNotice("SOXL", at("2026-12-07T20:30:00-05:00")));
  assert.ok(usBlueOceanQuoteNotice("SOXL", at("2026-12-07T20:59:59-05:00")));
  assert.equal(usBlueOceanQuoteNotice("SOXL", at("2026-12-07T21:00:00-05:00")), null);
});

test("EDT(2026-08-06 목) 경계: 20:29:59 null / 20:30:00 표시 / 20:59:59 표시 / 21:00:00 null", () => {
  assert.equal(usBlueOceanQuoteNotice("SOXL", at("2026-08-06T20:29:59-04:00")), null);
  assert.ok(usBlueOceanQuoteNotice("SOXL", at("2026-08-06T20:30:00-04:00")));
  assert.ok(usBlueOceanQuoteNotice("SOXL", at("2026-08-06T20:59:59-04:00")));
  assert.equal(usBlueOceanQuoteNotice("SOXL", at("2026-08-06T21:00:00-04:00")), null);
});

test("주말 거래일: 금요일 밤은 침묵, 일요일 밤(거래일 월요일)은 표시", () => {
  assert.equal(usBlueOceanQuoteNotice("SOXL", at("2026-12-04T20:45:00-05:00")), null);
  assert.ok(usBlueOceanQuoteNotice("SOXL", at("2026-12-06T20:45:00-05:00")));
});

test("주간거래 밖(정규장) 시각에는 표시하지 않는다", () => {
  assert.equal(usBlueOceanQuoteNotice("SOXL", at("2026-12-07T12:00:00-05:00")), null);
});
