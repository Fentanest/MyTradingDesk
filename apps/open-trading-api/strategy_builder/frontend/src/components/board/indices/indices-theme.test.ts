import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { SERIES_PALETTE, TRADING_VIEW_THEMES, directionColors } from "@/generated/frontend-shared/design/tokens";
import { buildCrosshairLegendNodes, indicesChartColors, indicesMovingAverageDefinitions } from "./IndicesWorkbenchChart";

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

test("BB-FE-023 crosshair legend uses safe DOM textContent without innerHTML XSS sink", () => {
  const chartSource = readFileSync(new URL("./IndicesWorkbenchChart.tsx", import.meta.url), "utf8");
  assert.doesNotMatch(chartSource, /\.innerHTML\s*=/);

  type FakeNode = {
    tag: string;
    style: Record<string, string>;
    textContent: string;
    children: FakeNode[];
    appendChild(child: FakeNode): FakeNode;
  };
  const fakeDoc = {
    createElement(tag: string): FakeNode {
      const node: FakeNode = {
        tag,
        style: {},
        textContent: "",
        children: [],
        appendChild(child: FakeNode) {
          this.children.push(child);
          return child;
        },
      };
      return node;
    },
  };
  const payload = `<img src=x onerror=alert(1)><script>evil()</script>`;
  const nodes = buildCrosshairLegendNodes(fakeDoc as unknown as Pick<Document, "createElement">, {
    primary: { open: 100, high: 110, low: 95, close: 105 },
    forming: true,
    overlays: [{ label: payload, color: "#123456", value: 42.5 }],
    normalize: false,
    colors: { muted: "#888", strongText: "#111", up: "#c00", down: "#00c" },
  }) as unknown as FakeNode[];

  assert.equal(nodes.length, 3);
  assert.equal(nodes[0].textContent, "형성 중 · 확정 전 값");
  const overlayRow = nodes[2];
  assert.equal(overlayRow.children.length, 3);
  assert.equal(overlayRow.children[1].tag, "span");
  assert.equal(overlayRow.children[1].textContent, payload);
  assert.equal(overlayRow.children[1].children.length, 0);
});
