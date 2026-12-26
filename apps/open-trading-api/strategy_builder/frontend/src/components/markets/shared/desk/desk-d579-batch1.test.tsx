import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
import type { DeskProductInfo } from "@/lib/api/product-info";
import { DeskProductInfoRefreshController } from "./DeskProductInfoSection";

const css = readFileSync(new URL("../../../../app/globals.css", import.meta.url), "utf8");
const deskPage = readFileSync(new URL("./DeskPage.tsx", import.meta.url), "utf8");
const deskChart = readFileSync(new URL("./DeskChartPanel.tsx", import.meta.url), "utf8");
const deskPanels = readFileSync(new URL("./DeskPanels.tsx", import.meta.url), "utf8");
const deskMobileHome = readFileSync(new URL("./mobile/DeskMobileHome.tsx", import.meta.url), "utf8");
const deskFlow = readFileSync(new URL("./DeskFlowPanel.tsx", import.meta.url), "utf8");
const chartTooltip = readFileSync(new URL("./useChartTooltip.tsx", import.meta.url), "utf8");
const deskSettings = readFileSync(new URL("./DeskSettingsModal.tsx", import.meta.url), "utf8");
const deskTrade = readFileSync(new URL("./DeskTradePanel.tsx", import.meta.url), "utf8");
const confirmSheet = readFileSync(new URL("../../../ui/DsConfirmSheet.tsx", import.meta.url), "utf8");

test("BB-WTS-UI-001 & BB-WTS-UI-019: 1440px kr/us topbar rules and semantic h1 landmark", () => {
  const block = css.match(/@media \(min-width: 1400px\) and \(max-width: 1680px\) \{([\s\S]*?)\n\}/)?.[1] ?? "";
  assert.match(block, /\[data-market="us"\] \.ds-topbar\.ds-desk-topbar/);
  assert.match(
    block,
    /\[data-market="kr"\] \.ds-desk-topbar \.ds-desk-symbol-meta,\s*\.ds-desk-page-scope\[data-market="us"\] \.ds-desk-topbar \.ds-desk-symbol-meta\s*\{\s*flex:\s*0 1 auto;\s*min-width:\s*0;\s*max-width:\s*168px;\s*\}/,
  );
  assert.match(block, /\.ds-icon-btn\s*\{\s*flex:\s*0 0 auto;/);
  assert.match(deskPage, /<h1 className="ds-topbar-title ds-desk-symbol-title">/);
});

test("BB-WTS-UI-002: compact desktop viewport prevents chart crush and rail/footer overlap", () => {
  assert.match(css, /@media \(max-height: 820px\), \(min-width: 901px\) and \(max-width: 1399px\)/);
  assert.match(css, /\.ds-desk-chart-column \[data-desk-chart-viewport\]\s*\{\s*min-height:\s*360px;/);
});

test("BB-WTS-UI-006: DeskMobileHome exposes theme toggle button with accessible label", () => {
  assert.match(deskMobileHome, /aria-label=\{theme === "light" \? "다크 테마로 전환" : "라이트 테마로 전환"\}/);
  assert.match(deskPage, /onToggleTheme=\{toggleTheme\}/);
});

test("BB-WTS-UI-010: watchlist filter removes callback-ref auto-focus, handles Escape, and shows settled empty state", () => {
  assert.doesNotMatch(deskPanels, /if \(el && filterVisible\) el\.focus\(\)/);
  assert.match(deskPanels, /e\.key !== "Escape"/);
  assert.match(deskPanels, /keyword && searchSettled && !searchPartial && visibleItems\.length === 0 && outsideItems\.length === 0/);
});

test("BB-WTS-UI-011, 015, 016, 017: chart scrollIntoView, OHLC keep-all, scaleMargins, left edge padding, and contrast", () => {
  assert.match(deskChart, /scrollIntoView\?\.\(\{\s*inline:\s*"nearest",\s*block:\s*"nearest"\s*\}\)/);
  assert.match(deskChart, /scaleMargins:\s*\{\s*top:\s*0\.14/);
  assert.match(deskChart, /fixLeftEdge:\s*false/);
  assert.match(deskChart, /wordBreak:\s*"keep-all"/);
  assert.match(deskChart, /theme === "light" \? "#0369a1" : "#38bdf8"/);
  assert.match(deskChart, /theme === "dark" \? TV_THEMES\.dark\.text : TV_THEMES\[theme\]\.muted/);
});

test("BB-WTS-UI-012 & BB-WTS-UI-013: mobile session menu compact and summary preserves disclosure marker", () => {
  assert.match(css, /\.ds-board-content summary\s*\{\s*display:\s*list-item;/);
  assert.doesNotMatch(css, /\.ds-board-content summary\s*\{\s*display:\s*flex;/);
  assert.match(css, /\.ds-global-rail-footer \.ds-session-menu > span:not\(\.ds-session-mode-badge\)\s*\{[^}]*clip:\s*rect\(0 0 0 0\)/);
});

test("BB-FE-022: InvestorRestCard resumes polling when document becomes visible again", async () => {
  const source = readFileSync(new URL("./DeskInvestorRest.tsx", import.meta.url), "utf8");
  const start = source.indexOf("  useEffect(() => {", source.indexOf("function InvestorRestCard"));
  const end = source.indexOf("  if (!enabled)", source.indexOf("  }, [surface, query, enabled]);", start));
  const effect = ts.transpile(source.slice(start, end), { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None });
  let calls = 0;
  let cleanup!: () => void;
  let visibilityHandler: (() => void) | undefined;
  const doc = {
    visibilityState: "hidden",
    addEventListener: (event: string, fn: () => void) => {
      if (event === "visibilitychange") visibilityHandler = fn;
    },
    removeEventListener: (event: string, fn: () => void) => {
      if (event === "visibilitychange" && visibilityHandler === fn) visibilityHandler = undefined;
    },
  };
  const create = new Function(
    "useEffect", "enabled", "surface", "query", "setState", "apiGet", "withDeskRequestTimeout",
    "AbortController", "setTimeout", "clearTimeout", "document", effect,
  );
  create(
    (fn: () => () => void) => { cleanup = fn(); },
    true, "program-time", "code=005930&exchange=J",
    () => {},
    async () => { calls += 1; return { status: "success", data: { available: true, columns: [], rows: [] } }; },
    (s: AbortSignal, fn: (s: AbortSignal) => Promise<unknown>) => fn(s),
    AbortController, () => 1, () => {}, doc,
  );
  await new Promise<void>((r) => setImmediate(r));
  assert.equal(calls, 0, "hidden initial mount does not fetch");
  doc.visibilityState = "visible";
  visibilityHandler?.();
  await new Promise<void>((r) => setImmediate(r));
  assert.equal(calls, 1, "returning to visible resumes refresh");
  cleanup();
  assert.equal(visibilityHandler, undefined, "cleanup unregisters visibilitychange listener");
});

test("BB-FE-024: tooltip guards zero-width rect and flow charts guard tip index access", () => {
  assert.match(chartTooltip, /if \(rect\.width <= 0 \|\| count <= 0\) return;/);
  assert.match(deskFlow, /tip && slots\[tip\.index\]/);
  assert.match(deskFlow, /tip && points\[tip\.index\]/);
});

test("BB-FE-025: DeskProductInfoRefreshController.setOnUpdate uses latest callback", async () => {
  const initial: DeskProductInfo = {
    market: "kr", symbol: "069500", productType: "etf", productLabel: "ETF",
    supportStatus: "supported", snapshotNature: "rest_snapshot",
    fetchedAt: "2026-12-10T03:04:05Z", sourceLabel: "한국투자증권 조회",
    facts: [], components: { status: "empty", items: [] }, unsupportedFields: [],
  };
  const updated = { ...initial, fetchedAt: "2026-12-10T04:00:00Z" };
  const calls: string[] = [];
  const ctrl = new DeskProductInfoRefreshController(
    initial,
    async () => updated,
    () => {},
    () => calls.push("stale"),
  );
  ctrl.setOnUpdate((next) => calls.push(`fresh:${next.fetchedAt}`));
  await ctrl.refresh();
  assert.deepEqual(calls, ["fresh:2026-12-10T04:00:00Z"]);
  ctrl.dispose();
});

test("BB-FE-027: confirmation sheet, settings modal, and desktop order modal use shared useFocusTrap with lockBodyScroll", () => {
  for (const [name, src] of [
    ["DsConfirmSheet", confirmSheet],
    ["DeskSettingsModal", deskSettings],
    ["DeskTradePanel", deskTrade],
  ] as const) {
    assert.match(src, /useFocusTrap/, `${name} imports/uses useFocusTrap`);
    assert.match(src, /lockBodyScroll:\s*true/, `${name} locks body scroll via useFocusTrap`);
  }
  assert.doesNotMatch(confirmSheet, /document\.body\.style\.overflow/);
});
