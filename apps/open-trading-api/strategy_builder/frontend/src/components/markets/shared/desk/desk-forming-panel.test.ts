/**
 * N15-R3-5 review repairs (Astra R35-01, R35-02) through the real panel
 * consumption paths: the SSR-rendered DeskChartPanel markup (the empty-chart
 * decision and its overlay) and the panel's pure live-tick function (the
 * exact datum handed to series.update / volume.update).
 */
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import Module, { createRequire } from "node:module";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { createElement, type ComponentType } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { directionColors, DESIGN_TOKENS, TRADING_VIEW_THEMES } from "@/generated/frontend-shared/design/tokens";
import { US_PRESENTATION } from "./presentation";
import type { DeskCandle } from "./types";
import type { DeskSessionFormingBar } from "./live/types";
import {
  deskFormingCandleStyle,
  deskFormingRender,
  deskLiveTickUpdate,
  type DeskFormingRender,
} from "./live/forming-render";
import { buildDeskIndicators } from "./live/indicators";
import { expireSessionForming } from "./live/session-forming";

// lightweight-charts 5 publishes an `import`-only ESM entry; this CJS-compiled
// runner cannot resolve it by name. Point the bare specifier at that same
// published ESM file (Node 22 require(esm)); no chart is created during SSR
// (effects do not run), so the real panel markup is rendered unchanged.
const chartsEntry = createRequire(import.meta.url)
  .resolve("lightweight-charts/package.json")
  .replace(/package\.json$/, "dist/lightweight-charts.production.mjs");
const resolver = Module as unknown as { _resolveFilename: (request: unknown, ...rest: unknown[]) => string };
const resolveOriginal = resolver._resolveFilename;
resolver._resolveFilename = function (request: unknown, ...rest: unknown[]) {
  return request === "lightweight-charts" ? chartsEntry : resolveOriginal.call(this, request, ...rest);
};
let panelComponent: ComponentType<Record<string, unknown>> | null = null;
async function loadPanel() {
  panelComponent ??= (await import("./DeskChartPanel")).DeskChartPanel as unknown as ComponentType<Record<string, unknown>>;
  return panelComponent;
}

const DAY = 86_400;
const D0 = 1_788_912_000; // 2026-09-09T00:00:00Z

function forming(extra: Partial<DeskSessionFormingBar>): DeskSessionFormingBar {
  return {
    schemaVersion: 1, displayOnly: true, symbol: "AAPL", tradingDate: "2026-09-09", session: "premarket",
    sessionStartTs: D0 + 8 * 3600, windowStart: D0 + 8 * 3600, windowEnd: D0 + 9 * 3600,
    authorityGeneration: "g", identityKey: "identity-premarket-0000", asOf: D0 + 9 * 3600,
    nextBoundaryTs: D0 + 13.5 * 3600, state: "available", reason: "verified_prefix",
    kind: "own_feed_aggregate", priceBasis: "raw",
    bar: Object.freeze({ time: D0, open: 120, high: 124, low: 119, close: 123, volume: 77, unsettled: true }),
    lastObservedPrefix: null, observedOneMinuteCount: 60, verifiedNoTradeCount: 0, requiredPrefixCount: 60,
    evidenceGeneration: "e", dataAsOf: D0 + 9 * 3600, dataAsOfReason: null, observedAt: D0 + 9 * 3600,
    validUntil: D0 + 9 * 3600 + 30, retryAt: D0 + 9 * 3600 + 30, deadlineMonoMs: 1_000_000,
    hasServerLifetime: true, capability: "confirmed", connection: "ok", diagnostics: null,
    supply: { source: "TR-1m", state: "unknown", reason: null, windowId: null, windowStart: null, windowEnd: null, policyRevision: null },
    ...extra,
  };
}

async function panelMarkup(candles: DeskCandle[] | undefined, sessionFormingBar: DeskSessionFormingBar | null) {
  const Panel = await loadPanel();
  return renderToStaticMarkup(createElement(Panel, {
    presentation: US_PRESENTATION,
    instrument: { code: "AAPL", name: "Apple", exchange: "NAS" },
    theme: "dark",
    candles,
    indicators: candles ? buildDeskIndicators(candles) : undefined,
    timeframe: "D",
    sessionFormingBar,
    liveBarPolicy: "official_regular_daily",
    status: { phase: "ready" },
  }));
}

test("R35-02 no official rows + own-feed F or paused prefix: the panel draws it, no empty-chart cover", async () => {
  const paused = forming({
    session: "daytime",
    state: "supply_paused",
    reason: "last_observed_prefix",
    bar: null,
    lastObservedPrefix: Object.freeze({ time: D0, open: 120, high: 122, low: 118, close: 119, volume: 9 }),
    supply: { source: "TR-1m", state: "supply_unavailable", reason: "sample_gap", windowId: "w", windowStart: 1, windowEnd: 2, policyRevision: "r" },
  });
  for (const [name, f] of [["own-feed", forming({})], ["paused", paused]] as const) {
    const html = await panelMarkup([], f);
    assert.doesNotMatch(html, /data-desk-chart-empty=/, name);
    assert.match(html, /data-desk-render-total="1"/, name);
    assert.match(html, /data-desk-forming-slot-status="appended"/, name);
    // The missing official history (so no indicators) is still told apart.
    assert.match(html, /data-desk-official-history-empty=""/, name);
    assert.match(html, /공식 이력 없음 · 오늘 칸만 표시 · 공식 지표 없음/, name);
  }
});

test("R35-02 no official rows and no drawable F (none, expired, unavailable): the empty state appears", async () => {
  const expired = expireSessionForming(forming({}));
  for (const [name, f] of [
    ["none", null],
    ["expired", expired],
    ["unavailable", forming({ state: "unavailable", reason: "evidence_unavailable_not_fetched", bar: null })],
  ] as const) {
    const html = await panelMarkup([], f);
    assert.match(html, /data-desk-chart-empty=""/, name);
    assert.match(html, /data-desk-render-total="0"/, name);
    assert.doesNotMatch(html, /data-desk-official-history-empty=/, name);
  }
  // Official rows present: never the cover, never the history notice.
  const rows: DeskCandle[] = [{ time: D0 - DAY, open: 1, high: 2, low: 0.5, close: 1.5, volume: 3, tradingDate: "2026-09-08" }];
  const html = await panelMarkup(rows, forming({}));
  assert.doesNotMatch(html, /data-desk-chart-empty=/);
  assert.doesNotMatch(html, /data-desk-official-history-empty=/);
  assert.match(html, /data-desk-render-total="2"/);
});

/* ── R35-01: official regular ticks keep the provider/seed source style ── */

function regularRows(): DeskCandle[] {
  return Array.from({ length: 30 }, (_, index) => ({
    time: D0 - (29 - index) * DAY,
    open: 100, high: 102, low: 98, close: 101, volume: 1_000,
    tradingDate: new Date((D0 - (29 - index) * DAY) * 1000).toISOString().slice(0, 10),
    ...(index === 29 ? { unsettled: true } : {}),
  }));
}

function providerRender(rows: DeskCandle[], kind: "provider_unsettled" | "quote_seed"): DeskFormingRender {
  return deskFormingRender({
    rows,
    forming: forming({
      session: "regular", kind, priceBasis: "official_regular",
      reason: kind === "quote_seed" ? "quote_seed_provisional" : "provider_unsettled",
      bar: { ...rows[rows.length - 1], unsettled: true },
    }),
    timeframe: "D", theme: "dark", market: "us", indicators: buildDeskIndicators(rows),
  });
}

const tick = (rows: DeskCandle[], render: DeskFormingRender, price: number, axis: "regular" | "after", held: DeskCandle | null = null) =>
  deskLiveTickUpdate({
    rows, held, render, policy: "official_regular_daily", candleAxis: null, deskChart: null,
    code: "AAPL", timeframe: "D", theme: "dark", market: "us",
    sample: { price, tsSec: D0 + 15 * 3600, axis, accVolume: 2_000 },
  });

test("R35-01 regular ticks on a provider/seed D keep its source style and follow the new direction", () => {
  const dir = directionColors("dark", "us");
  for (const kind of ["provider_unsettled", "quote_seed"] as const) {
    const rows = regularRows();
    const render = providerRender(rows, kind);
    assert.equal(render.slot.status, "styled_existing");
    // Up tick (close 105 > open 100), then down tick continuing from it.
    const up = tick(rows, render, 105, "regular");
    assert.equal(up.kind, "update", kind);
    if (up.kind !== "update") return;
    const upStyle = deskFormingCandleStyle(kind, "dark", "us", true);
    assert.deepEqual(
      [up.candle.color, up.candle.borderColor, up.candle.wickColor, up.volume.color],
      [upStyle.color, upStyle.borderColor, upStyle.wickColor, upStyle.volumeColor],
      kind,
    );
    assert.equal(up.candle.close, 105);
    assert.equal(up.candle.formingSlot, kind);
    assert.equal(up.volume.value, 2_000);
    const down = tick(rows, render, 95, "regular", up.bar);
    assert.equal(down.kind, "update");
    if (down.kind !== "update") return;
    const downStyle = deskFormingCandleStyle(kind, "dark", "us", false);
    assert.equal(down.candle.color, downStyle.color, `${kind} direction follows the tick`);
    assert.equal(down.candle.borderColor, downStyle.borderColor);
    assert.equal(down.candle.high, 105, "merge continues from the held bar");
    if (kind === "provider_unsettled") {
      assert.equal(up.candle.color, dir.up);
      assert.equal(down.candle.color, dir.down);
      assert.equal(down.candle.borderColor, DESIGN_TOKENS.dark.primary);
    } else {
      assert.equal(down.candle.borderColor, TRADING_VIEW_THEMES.dark.muted);
    }
    // The merge base / official value carries no display metadata.
    for (const key of ["color", "borderColor", "wickColor", "formingSlot"]) {
      assert.ok(!(key in up.bar), `${kind}: ${key} leaked into the official value`);
    }
    assert.deepEqual(rows, regularRows(), "official rows (indicator input) untouched");
    // Non-regular ticks never touch the official D.
    assert.equal(tick(rows, render, 110, "after").kind, "none");
  }
});

test("R35-01 no tick paints an own-feed slot; a plain official D tick keeps its plain datum", () => {
  const rows = regularRows().map((row) => ({ ...row, unsettled: undefined }));
  const slot = deskFormingRender({
    rows, forming: forming({ bar: Object.freeze({ time: D0 + DAY, open: 1, high: 2, low: 0.5, close: 1.5, volume: 1 }) }),
    timeframe: "D", theme: "dark", market: "us",
  });
  assert.equal(slot.slot.status, "appended");
  assert.equal(tick(rows, slot, 105, "regular").kind, "none");
  // No forming object: an unsettled official D updates without a forming style.
  const plainRows = regularRows();
  const plain = deskFormingRender({ rows: plainRows, forming: null, timeframe: "D", theme: "dark", market: "us" });
  const result = tick(plainRows, plain, 105, "regular");
  assert.equal(result.kind, "update");
  if (result.kind === "update") {
    assert.equal(result.candle.color, undefined);
    assert.equal(result.candle.formingSlot, undefined);
    assert.equal(result.volume.color, undefined);
  }
});

test("R35-01 the panel hands the pure tick result itself to series.update / volume.update", () => {
  const panel = readFileSync(new URL("./DeskChartPanel.tsx", import.meta.url), "utf8");
  const apply = panel.slice(panel.indexOf("const applyLiveSample = useCallback("), panel.indexOf("[instrument.code, presentation],"));
  assert.match(apply, /const result = deskLiveTickUpdate\(\{/);
  assert.match(apply, /render: formingRenderRef\.current,/);
  assert.match(apply, /series\.update\(result\.candle as never\);/);
  assert.match(apply, /vol\.update\(result\.volume as never\);/);
  assert.match(apply, /liveBarRef\.current = \{ src: rowsNow, bar \};/);
  assert.doesNotMatch(apply, /mergeLiveSample|series\.update\(bar/);
  assert.match(panel, /const \{ chartEmpty: staticChartEmpty, officialHistoryEmpty \} = deskChartEmptyState\(formingRender\);/);
  assert.match(panel, /\{chartEmpty && \(/);
});

test("W4a-F1 panel status-only changes preserve series effect dependencies and application identity", () => {
  const panel = readFileSync(new URL("./DeskChartPanel.tsx", import.meta.url), "utf8");
  const dataEffect = panel.slice(panel.lastIndexOf("  useEffect(() => {", panel.indexOf("candleRef.current.setData(")))
    .match(/^[\s\S]*?\n  \}, \[[^\]]+\]\);/)?.[0] ?? "";
  assert.match(dataEffect, /candleRef\.current\.setData\(/);
  // W8-2 (PLAN-W8 §3) separates RS updates from the candle/MA data effect.
  assert.equal(dataEffect.match(/\}, \[([^\]]+)\]\);\s*$/)?.[1],
    "historyKey, formingRender, ind, applyVisibleBars, timeframe, sessionFormingBar, officialCandles, rows, theme, presentation.id");
  const rsEffect = panel.slice(panel.lastIndexOf("  useEffect(() => {", panel.indexOf("linesRef.current?.rs.setData(")), panel.indexOf("// A status-only transition")).trim();
  assert.match(rsEffect, /^useEffect\(\(\) => \{\s*linesRef\.current\?\.rs\.setData\(rs as never\);\s*\}, \[rs, presentation\]\);$/);
  const phaseEffect = panel.slice(panel.indexOf("// A status-only transition"), panel.indexOf("/* ── 라이브 틱"));
  assert.match(phaseEffect, /\}, \[status\.phase\]\);/);
  // Run the real lightweight callback with only its DOM/status inputs. Any
  // accidental chart write fails because no chart or series exists here.
  const callback = phaseEffect.match(/useEffect\(\(\) => \{([\s\S]*)\}, \[status\.phase\]\);/)?.[1];
  assert.ok(callback);
  const applied = { code: "005930", session: "J", timeframe: "D", phase: "pending", generation: 7, at: 1234, count: 30 };
  const dataset = { deskCandlesApplied: JSON.stringify(applied), deskCandlesGeneration: "7" };
  runInNewContext(`(() => {${callback}})()`, { containerRef: { current: { dataset } }, status: { phase: "failed" } });
  assert.deepEqual(JSON.parse(dataset.deskCandlesApplied), { ...applied, phase: "failed" });
  assert.equal(dataset.deskCandlesGeneration, "7");
});
