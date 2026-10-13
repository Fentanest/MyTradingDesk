import assert from "node:assert/strict";
import test from "node:test";
import { indexDataNotice } from "./index-display";

test("UI-060 달력 미확정 오류는 당일 데이터 안내로 표시한다", () => {
  assert.equal(
    indexDataNotice("WTS market calendar has no finalized open day", true),
    "장운영 캘린더를 확인할 수 없어 당일 데이터를 불러오지 못했습니다.",
  );
});

test("지수 차트의 다른 실패와 미확인 구간은 달력 오류로 단정하지 않는다", () => {
  assert.equal(indexDataNotice("LS index series is unavailable", false), "지수 차트를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.");
  assert.equal(indexDataNotice(undefined, true), "당일 데이터가 없습니다. 당일 전체 구간을 확인하지 못했습니다.");
});

test("UI-059 missing source minutes explain incomplete coverage without claiming a calendar failure", () => {
  assert.equal(indexDataNotice("시세 캐시 미확보: gap", true), "당일 데이터의 일부 구간을 확보하지 못해 차트를 표시할 수 없습니다.");
});
