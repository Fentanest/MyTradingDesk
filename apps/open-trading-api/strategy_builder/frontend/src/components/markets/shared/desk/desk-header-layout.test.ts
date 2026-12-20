import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const page = readFileSync(new URL("./DeskPage.tsx", import.meta.url), "utf8");
const css = readFileSync(new URL("../../../../app/globals.css", import.meta.url), "utf8");

test("R4-P2-1 데스크 헤더 현재가는 줄바꿈하지 않고 고정 폭이다", () => {
  const priceSpans = [...page.matchAll(/<span[\s\S]*?data-desk-current-price=""/g)].map(match => match[0]);
  assert.equal(priceSpans.length, 2, "현재가·대체 현재가 span 두 곳");
  for (const span of priceSpans) {
    assert.match(span, /whiteSpace:\s*"nowrap"/);
    assert.match(span, /flex:\s*"none"/);
  }
  assert.match(css, /\.ds-desk-topbar \[data-desk-current-price\]\s*\{[^}]*white-space:\s*nowrap;[^}]*flex:\s*none;/);
});

test("R4-P2-1 국장 1440px 헤더는 종목명 고정폭·보조 칩 컴팩트로 한 줄을 유지한다", () => {
  const block = css.match(/@media \(min-width: 1400px\) and \(max-width: 1680px\) \{([\s\S]*?)\n\}/)?.[1] ?? "";
  assert.match(block, /\.ds-desk-page-scope\[data-market="kr"\] \.ds-topbar\.ds-desk-topbar[\s\S]*?flex-wrap:\s*nowrap;/);
  assert.match(block, /\.ds-desk-topbar \.ds-desk-symbol-title\s*\{\s*flex:\s*0 0 auto;/);
  assert.match(block, /\.ds-desk-topbar \.ds-badge\s*\{\s*padding-left:\s*6px;\s*padding-right:\s*6px;/);
  assert.match(block, /\.ds-desk-topbar \.ds-btn\s*\{\s*padding-left:\s*6px;\s*padding-right:\s*6px;/);
});
