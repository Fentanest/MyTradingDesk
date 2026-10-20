import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const page = fs.readFileSync(new URL("../../app/markets/investor-aggregates/page.tsx", import.meta.url), "utf8");

// SW-P16 D49: 고정 문구라 데이터가 와도 사라지지 않던 「확인 중」 두 곳.
test("investor aggregates page has no permanent 'checking' labels", () => {
  assert.doesNotMatch(page, /단위 확인 중/);
  assert.doesNotMatch(page, /조회 범위 확인 중/);
  assert.doesNotMatch(page, /kospi200_support_status/);
});

// acml_vol 은 주 단위(10/20 005930 16,561,224 = 같은 날 KRX 일봉 거래량) — 표·카드 모두 단위를 밝힌다.
test("investor aggregates volume columns state the share unit", () => {
  assert.equal(page.match(/label: "거래량 \(주\)"/g)?.length, 2);
  assert.equal(page.match(/>주<\/small>/g)?.length, 2);
});
