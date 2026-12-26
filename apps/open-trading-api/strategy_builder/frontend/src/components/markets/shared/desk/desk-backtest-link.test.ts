import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { buildBacktestDeskUrl } from "./desk-backtest-link";

test("D574-P2-5 데스크 백테스트 바로가기는 현재 종목·시장·테마를 BT 경로로 전달한다", () => {
  assert.equal(
    buildBacktestDeskUrl({
      symbol: "005930",
      market: "kr",
      theme: "dark",
      envOverride: undefined,
      currentLocation: { protocol: "http:", hostname: "192.0.2.10" },
    }),
    "http://192.0.2.10:8081/backtest/backtest?market=kr&symbol=005930&theme=dark",
  );
  assert.equal(
    buildBacktestDeskUrl({
      symbol: "",
      market: "us",
      theme: "light",
      envOverride: "https://192.0.2.10:8443",
      currentLocation: { protocol: "http:", hostname: "192.0.2.10" },
    }),
    "http://192.0.2.10:8081/backtest/backtest?market=us&theme=light",
  );
  assert.equal(
    buildBacktestDeskUrl({
      symbol: "AAPL",
      market: "us",
      theme: "dark",
      envOverride: "http://localhost:8081",
      currentLocation: { protocol: "http:", hostname: "192.0.2.10" },
    }),
    "http://192.0.2.10:8081/backtest/backtest?market=us&symbol=AAPL&theme=dark",
  );
  assert.equal(
    buildBacktestDeskUrl({ symbol: "005930", market: "kr", theme: "light" }),
    "/backtest/backtest?market=kr&symbol=005930&theme=light",
  );

  const page = readFileSync(new URL("./DeskPage.tsx", import.meta.url), "utf8");
  assert.match(page, /data-testid="desk-backtest-link"/);
  assert.match(page, /target="_blank" rel="noreferrer"/);
  assert.match(page, />백테스트 ↗<\/a>/);
  assert.match(page, /buildBacktestDeskUrl\(\{/);
  assert.match(page, /<span className="ds-desk-symbol-code">\{selected\}<\/span>/);
});

test("D574-P2-2/P2-3/P3-1 CSS 는 KPI 줄임 방지와 768 높이 레일 간격·종목코드 보호를 담는다", () => {
  const css = readFileSync(new URL("../../../../app/globals.css", import.meta.url), "utf8");
  assert.match(css, /\.ds-desk-kpi-card\s*\{\s*min-width: 0;\s*overflow: hidden;/);
  assert.match(css, /\.ds-data-lg\.ds-desk-kpi-value\s*\{[\s\S]*?font-variant-numeric: tabular-nums;[\s\S]*?white-space: nowrap;[\s\S]*?font-size: clamp\(13px, 1\.25vw, 17px\);/);
  assert.match(css, /@media \(max-width: 1200px\)[\s\S]*?\.ds-grid-4\.ds-desk-kpi-grid\s*\{\s*grid-template-columns: repeat\(2, minmax\(0, 1fr\)\);/);
  assert.match(css, /\.ds-desk-symbol-code\s*\{\s*flex-shrink: 0;\s*\}/);
  assert.match(
    css,
    /\.ds-desk-page-scope\[data-market="kr"\] \.ds-desk-topbar \.ds-desk-symbol-meta,\s*\.ds-desk-page-scope\[data-market="us"\] \.ds-desk-topbar \.ds-desk-symbol-meta\s*\{\s*flex: 0 1 auto;\s*min-width: 0;\s*max-width: 168px;\s*\}/,
  );
  const primitives = readFileSync(new URL("../../../../generated/frontend-shared/design/primitives.css", import.meta.url), "utf8");
  assert.match(primitives, /@media \(min-width: 901px\) and \(max-height: 820px\)/);
  assert.match(primitives, /\.ds-global-rail-home \{ height: 42px; \}/);
  assert.match(primitives, /\.ds-global-rail-items \{ gap: 1px; padding: 2px var\(--ds-space-xxs\); \}/);
  assert.match(primitives, /\.ds-global-rail-link \{ min-height: 38px; gap: 1px; \}/);
});
