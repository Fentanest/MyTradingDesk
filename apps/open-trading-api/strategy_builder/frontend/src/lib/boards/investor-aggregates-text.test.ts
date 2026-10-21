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

// SW-P16-F1 INV-04·INV-06: 끝난 거래일도 가집계는 잠정치로 밝히고, 의미 없는 칩은 두지 않는다.
test("investor aggregates labels provisional data and drops internal chips", () => {
  assert.match(page, /title="투자자 매매동향"/);
  assert.match(page, /장중 잠정치/);
  assert.doesNotMatch(page, />전체표</);
  assert.doesNotMatch(page, /실데이터 ·|^\s*실데이터\s*$/m);
  assert.match(page, /기타법인·단체/);
});
