import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { indexAllLogicalRange, indexAxisLeftPaddingBars } from "./index-display";

test("R4-P3-1 ALL 차트 첫 날짜 눈금이 잘리지 않도록 좌측 논리 여백을 확보한다", () => {
  const rows = 250; // 2006~2026 년봉
  const width = 686;
  const left = indexAxisLeftPaddingBars(rows, width);
  assert.ok(left > 10);
  const range = indexAllLogicalRange(rows, width)!;
  assert.ok(range.from < -0.5, "첫 봉은 논리 0보다 오른쪽에 놓인다");
  assert.equal(range.to, rows - 0.5 + 10);
  // 첫 봉 중심의 픽셀 여백이 라벨 절반(48px)+여유(6px) 이상이어야 한다.
  const span = rows + left + 10;
  const marginPx = (left + 0.5) * (width / span);
  assert.ok(marginPx >= 54, `left margin ${marginPx}px`);
});

test("R4-P3-1 좁은 폭·많은 봉에서도 여백이 비례해 늘고 빈 데이터는 null", () => {
  assert.ok(indexAxisLeftPaddingBars(500, 360) > indexAxisLeftPaddingBars(500, 1200));
  assert.equal(indexAxisLeftPaddingBars(0, 686), 0);
  assert.equal(indexAllLogicalRange(0, 686), null);
});
