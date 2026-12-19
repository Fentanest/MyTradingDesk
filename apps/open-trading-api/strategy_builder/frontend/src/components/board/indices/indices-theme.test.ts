import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { SERIES_PALETTE, TRADING_VIEW_THEMES, directionColors } from "@/generated/frontend-shared/design/tokens";
import { indicesChartColors, indicesMovingAverageDefinitions } from "./IndicesWorkbenchChart";

test("P3-1 indices chart colors follow light/dark theme tokens instead of fixed dark", () => {
  for (const theme of ["light", "dark"] as const) {
    const colors = indicesChartColors(theme);
    assert.equal(colors.bg, TRADING_VIEW_THEMES[theme].bg);
    assert.equal(colors.text, TRADING_VIEW_THEMES[theme].text);
    assert.equal(colors.ma20, SERIES_PALETTE[theme].ma20);
    assert.equal(colors.ma50, SERIES_PALETTE[theme].wma30);
    assert.equal(colors.ma100, SERIES_PALETTE[theme].ma60);
    assert.equal(colors.ma200, SERIES_PALETTE[theme].ma120);
    const ma = indicesMovingAverageDefinitions(theme);
    assert.deepEqual(ma.map(item => item.color), [colors.ma20, colors.ma50, colors.ma100, colors.ma200]);
  }
  assert.equal(indicesChartColors().bg, "#ffffff", "default theme is light");
  assert.notEqual(indicesChartColors("light").bg, indicesChartColors("dark").bg);
  assert.notEqual(directionColors("light", "kr").up, directionColors("dark", "kr").up);
  const chart = readFileSync(new URL("./IndicesWorkbenchChart.tsx", import.meta.url), "utf8");
  assert.doesNotMatch(chart, /TRADING_VIEW_THEMES\.dark/);
  assert.doesNotMatch(chart, /SERIES_PALETTE\.dark/);
  assert.match(chart, /chart\.applyOptions\(/);
  const page = readFileSync(new URL("./IndicesWorkbenchPage.tsx", import.meta.url), "utf8");
  assert.match(page, /<IndicesWorkbenchChart[\s\S]*?theme=\{theme\}/);
});

test("P3-1 header and toolbar CSS carry the desktop single-line and mobile compact rules", () => {
  const css = readFileSync("src/app/globals.css", "utf8");
  assert.match(css, /@media \(min-width: 1400px\) and \(max-width: 1680px\)[\s\S]*?\.ds-desk-page-scope\[data-market="kr"\] \.ds-topbar\.ds-desk-topbar[\s\S]*?flex-wrap: nowrap;/);
  assert.match(css, /\.ds-desk-chart-toolbar/);
  assert.match(css, /@media \(max-width: 900px\)[\s\S]*?\.ds-desk-chart-timeframes[\s\S]*?flex-wrap: nowrap;[\s\S]*?overflow-x: auto;/);
  assert.match(css, /\.ds-desk-chart-timeframes > \* \{ flex-shrink: 0; \}/);
  const panel = readFileSync("src/components/markets/shared/desk/DeskFeaturePanels.tsx", "utf8");
  assert.match(panel, /data-testid="today-coverage-info"[^>]*whitespace-nowrap[^>]*whiteSpace: "nowrap"/);
});
