/**
 * N15-R3-5 (F-6) — the D today cell's source, colour/border (design tokens),
 * overlay slot, indicator exclusion and session-transition atomicity.
 * Pure render data only; the actual browser is R3-6b.
 */
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import {
  DESIGN_TOKENS,
  TRADING_VIEW_THEMES,
  directionColors,
  withAlpha,
  type MarketId,
  type ThemeName,
} from "@/generated/frontend-shared/design/tokens";
import type { DeskCandle } from "./types";
import type { DeskSessionFormingBar } from "./live/types";
import {
  deskFormingCandleStyle,
  deskFormingRender,
  deskLiveTickUpdate,
  deskVisibleBarCount,
  deskVisibleLogicalRange,
  type DeskFormingSlotKind,
} from "./live/forming-render";
import { buildDeskIndicators, deskIndicatorSegments } from "./live/indicators";
import { planLiveBar } from "./live/chart-bar";
import { sessionFormingBadge, sessionFormingTooltip } from "./live/session-forming";

const DAY = 86_400;
const D0 = 1_788_912_000; // 2026-09-09T00:00:00Z (a D label: UTC midnight)

function official(count: number, lastUnsettled = false, end = D0): DeskCandle[] {
  return Array.from({ length: count }, (_, index) => {
    const close = 100 + index;
    const time = end - (count - 1 - index) * DAY;
    return {
      time,
      open: close - 1,
      high: close + 2,
      low: close - 3,
      close,
      volume: 1_000 + index,
      tradingDate: new Date(time * 1000).toISOString().slice(0, 10),
      ...(lastUnsettled && index === count - 1 ? { unsettled: true } : {}),
    };
  });
}

function forming(extra: Partial<DeskSessionFormingBar>): DeskSessionFormingBar {
  return {
    schemaVersion: 1,
    displayOnly: true,
    symbol: "AAPL",
    tradingDate: "2026-09-09",
    session: "regular",
    sessionStartTs: D0 + 13.5 * 3600,
    windowStart: D0 + 13.5 * 3600,
    windowEnd: D0 + 20 * 3600,
    authorityGeneration: "g",
    identityKey: "identity-regular-000000",
    asOf: D0 + 14 * 3600,
    nextBoundaryTs: D0 + 20 * 3600,
    state: "available",
    reason: "provider_unsettled",
    kind: "provider_unsettled",
    priceBasis: "official_regular",
    bar: null,
    lastObservedPrefix: null,
    observedOneMinuteCount: null,
    verifiedNoTradeCount: null,
    requiredPrefixCount: null,
    evidenceGeneration: null,
    dataAsOf: null,
    dataAsOfReason: "provider_data_as_of_unreported",
    observedAt: D0 + 13 * 3600 + 40 * 60,
    validUntil: D0 + 14 * 3600 + 20,
    retryAt: D0 + 14 * 3600 + 20,
    deadlineMonoMs: 1_000_000,
    hasServerLifetime: true,
    capability: "confirmed",
    connection: "ok",
    diagnostics: null,
    supply: { source: "TR-D", state: "unknown", reason: null, windowId: null, windowStart: null, windowEnd: null, policyRevision: null },
    ...extra,
  };
}

const bar = (time: number, open: number, close: number, extra: Partial<DeskCandle> = {}): DeskCandle =>
  Object.freeze({ time, open, high: Math.max(open, close) + 1, low: Math.min(open, close) - 1, close, volume: 77, ...extra });

const providerF = (rows: DeskCandle[], kind: "provider_unsettled" | "quote_seed" = "provider_unsettled") => {
  const last = rows[rows.length - 1];
  return forming({
    kind,
    reason: kind === "quote_seed" ? "quote_seed_provisional" : "provider_unsettled",
    bar: { ...last, unsettled: true, origin: kind },
  });
};

const ownF = (time: number, extra: Partial<DeskSessionFormingBar> = {}) =>
  forming({
    session: "premarket",
    identityKey: "identity-premarket-0000",
    kind: "own_feed_aggregate",
    reason: "verified_prefix",
    priceBasis: "raw",
    bar: bar(time, 120, 123, { unsettled: true, origin: "own_feed_aggregate" }),
    dataAsOf: D0 + 9 * 3600,
    dataAsOfReason: null,
    observedOneMinuteCount: 60,
    verifiedNoTradeCount: 2,
    requiredPrefixCount: 62,
    supply: { source: "TR-1m", state: "unknown", reason: null, windowId: null, windowStart: null, windowEnd: null, policyRevision: null },
    ...extra,
  });

const render = (
  rows: DeskCandle[],
  f: DeskSessionFormingBar | null,
  timeframe = "D",
  theme: ThemeName = "light",
  market: MarketId = "us",
) => deskFormingRender({ rows, forming: f, timeframe, theme, market, indicators: buildDeskIndicators(rows) });

test("N15-R3-5 regular/after provider D styles its own official row; values, indicators and ticks are kept", () => {
  for (const kind of ["provider_unsettled", "quote_seed"] as const) {
    const rows = official(30, true);
    const out = render(rows, providerF(rows, kind));
    assert.equal(out.slot.status, "styled_existing", kind);
    assert.equal(out.total, rows.length, "no extra slot for the provider D");
    const cell = out.candles[rows.length - 1];
    const style = deskFormingCandleStyle(kind, "light", "us", true);
    assert.equal(cell.color, style.color);
    assert.equal(cell.borderColor, style.borderColor);
    assert.equal(cell.wickColor, style.wickColor);
    assert.equal(out.volumes[rows.length - 1].color, style.volumeColor);
    assert.equal(cell.formingSlot, kind);
    // Same row: same values and still the regular-authority tick target.
    for (const key of ["time", "open", "high", "low", "close", "volume"] as const) {
      assert.equal(cell[key], rows[rows.length - 1][key]);
    }
    assert.equal(cell.unsettled, true);
    // Existing indicators include this provider row (regular inputs).
    assert.equal(out.indicatorRows, rows);
    assert.equal(out.indicatorBasis.tradingDate, "2026-09-09");
    assert.equal(out.indicatorBasis.includesUnsettled, true);
    // Only the target row is restyled.
    assert.deepEqual(out.candles.slice(0, -1), rows.slice(0, -1));
  }
  // A provider F whose base row is absent is never invented.
  const rows = official(5);
  const orphan = forming({ bar: bar(D0 + DAY, 1, 2) });
  const out = render(rows, orphan);
  assert.equal(out.slot.status, "provider_row_absent");
  assert.equal(out.candles.length, rows.length);
});

test("N15-R3-5 own-feed F without a base row is drawn as a server-only overlay slot after the official rows", () => {
  const rows = official(40);
  const f = ownF(D0 + DAY); // premarket of the next trading date
  const out = render(rows, f);
  assert.equal(out.slot.status, "appended");
  assert.equal(out.total, rows.length + 1);
  const slot = out.candles.at(-1)!;
  assert.equal(slot.time, D0 + DAY);
  assert.deepEqual([slot.open, slot.high, slot.low, slot.close, slot.volume], [120, 124, 119, 123, 77]);
  assert.equal(slot.formingSlot, "own_feed_aggregate");
  // Never a tick target and never browser-assembled: the server marked its
  // bar `unsettled`, the slot drops it, so the live-bar rule skips it.
  assert.equal(f.bar?.unsettled, true);
  assert.equal(slot.unsettled, undefined);
  assert.equal(planLiveBar(slot, "D", D0 + DAY + 3600).kind, "skip");
  assert.equal(planLiveBar(rows.at(-1)!, "D", D0 + DAY + 3600).kind, "skip", "official settled row");
  const style = deskFormingCandleStyle("own_feed_aggregate", "light", "us", true);
  assert.deepEqual(
    [slot.color, slot.borderColor, slot.wickColor, out.volumes.at(-1)!.color],
    [style.color, style.borderColor, style.wickColor, style.volumeColor],
  );
  // The official rows (and so every indicator input) are untouched.
  assert.equal(out.indicatorRows, rows);
  assert.deepEqual(out.candles.slice(0, -1), rows);
  assert.equal(out.indicatorBasis.tradingDate, "2026-09-09");
  assert.equal(out.indicatorBasis.includesUnsettled, false);
});

test("N15-R3-5 20:00 next-trading-day F is kept; a same-label official D wins; an older label is never drawn", () => {
  const rows = official(10); // last = 2026-09-09, just settled at 20:00
  const next = render(rows, ownF(D0 + DAY, { session: "daytime" }));
  assert.equal(next.slot.status, "appended", "the next trading date label is not a future bar to drop");
  assert.equal(next.candles.at(-1)!.time, D0 + DAY);
  const same = render(rows, ownF(D0));
  assert.equal(same.slot.status, "duplicate_suppressed");
  assert.equal(same.candles.length, rows.length);
  assert.equal(same.candles.filter((row) => row.time === D0).length, 1);
  assert.equal(same.candles.at(-1)!.close, rows.at(-1)!.close, "official value kept");
  const older = render(rows, ownF(D0 - 20 * DAY));
  assert.equal(older.slot.status, "out_of_order");
  assert.equal(older.candles.length, rows.length);
  // An empty official series still shows the server slot.
  assert.equal(render([], ownF(D0)).slot.status, "appended");
});

test("N15-R3-5 supply-paused last verified prefix is a paused overlay, never current", () => {
  const rows = official(10);
  const prefix = Object.freeze({ ...bar(D0 + DAY, 120, 118), tradingDate: "2026-09-10" });
  const paused = ownF(D0 + DAY, {
    session: "daytime",
    state: "supply_paused",
    reason: "last_observed_prefix",
    bar: null,
    lastObservedPrefix: prefix,
    supply: { source: "TR-1m", state: "supply_unavailable", reason: "sample_gap", windowId: "w", windowStart: 1, windowEnd: 2, policyRevision: "r" },
  });
  const out = render(rows, paused);
  assert.equal(out.slot.status, "appended");
  assert.equal(out.slot.kind, "paused_prefix");
  const slot = out.candles.at(-1)!;
  assert.equal(slot.close, 118);
  assert.equal(slot.unsettled, undefined);
  const style = deskFormingCandleStyle("paused_prefix", "light", "us", false);
  assert.equal(slot.color, style.color);
  assert.equal(slot.borderColor, TRADING_VIEW_THEMES.light.muted);
  // No prefix (null) = nothing drawn.
  const empty = render(rows, { ...paused, reason: "no_observed_prefix", lastObservedPrefix: null });
  assert.equal(empty.slot.status, "none");
  assert.equal(empty.candles.length, rows.length);
  // Unavailable / no_trade / stale / lost carry no drawn value either.
  for (const state of ["unavailable", "no_trade", "stale"] as const) {
    assert.equal(render(rows, { ...ownF(D0 + DAY), state }).slot.status, "none", state);
  }
});

test("N15-R3-5 W/M/Y and minute frames never get an F slot or a forming style", () => {
  const rows = official(12, true);
  for (const timeframe of ["W", "M", "Y", "1m", "3m"]) {
    for (const f of [ownF(D0 + DAY), providerF(rows)]) {
      const out = render(rows, f, timeframe);
      assert.equal(out.slot.status, "none", timeframe);
      assert.equal(out.total, rows.length);
      assert.deepEqual(out.candles, rows, timeframe);
      assert.ok(out.candles.every((row) => !("formingSlot" in row)));
    }
  }
});

test("N15-R3-5 colour and border are design tokens and distinct per source, in every theme and market", () => {
  const kinds: DeskFormingSlotKind[] = ["provider_unsettled", "quote_seed", "own_feed_aggregate", "paused_prefix"];
  for (const theme of ["light", "dark"] as const) {
    for (const market of ["us", "kr"] as const) {
      for (const rising of [true, false]) {
        const dir = directionColors(theme, market);
        const body = rising ? dir.up : dir.down;
        const primary = DESIGN_TOKENS[theme].primary;
        const muted = TRADING_VIEW_THEMES[theme].muted;
        const allowed = new Set([
          body, primary, muted,
          ...[0.18, 0.25, 0.45, 0.55].flatMap((a) => [withAlpha(body, a), withAlpha(primary, a), withAlpha(muted, a)]),
        ]);
        const styles = kinds.map((kind) => deskFormingCandleStyle(kind, theme, market, rising));
        for (const style of styles) {
          for (const value of Object.values(style)) assert.ok(allowed.has(value), `${theme}/${market}: ${value}`);
        }
        const keys = styles.map((s) => `${s.color}|${s.borderColor}|${s.wickColor}`);
        assert.equal(new Set(keys).size, kinds.length, `${theme}/${market}: styles must differ`);
        // Border alone separates provider vs seed, own-feed vs paused.
        assert.notEqual(styles[0].borderColor, styles[1].borderColor);
        assert.notEqual(styles[2].borderColor, styles[3].borderColor);
      }
    }
  }
});

test("N15-R3-5 session transitions swap source, colour, notice, tooltip and authority from one object", () => {
  const regularRows = official(20, true);
  const steps: Array<[string, DeskCandle[], DeskSessionFormingBar]> = [
    ["premarket", official(19, false, D0 - DAY), ownF(D0)],
    ["regular", regularRows, providerF(regularRows)],
    ["after", regularRows, { ...providerF(regularRows), session: "after", identityKey: "identity-after-000000000" }],
    ["daytime", official(20), ownF(D0 + DAY, { session: "daytime", identityKey: "identity-daytime-0000000" })],
  ];
  let previous: { key: string; kind: string | null; border: string | undefined; tooltip: string; badge: string } | null = null;
  for (const [session, rows, f] of steps) {
    const out = render(rows, f);
    const badge = sessionFormingBadge(f);
    const tooltip = sessionFormingTooltip(f, out.indicatorBasis);
    // Every surface agrees with this object's kind.
    assert.equal(out.slot.kind, f.kind, session);
    assert.equal(out.slot.style?.borderColor, deskFormingCandleStyle(f.kind!, "light", "us", f.bar!.close >= f.bar!.open).borderColor);
    const own = f.kind === "own_feed_aggregate";
    assert.equal(out.slot.status, own ? "appended" : "styled_existing", session);
    assert.match(badge.text, own ? /오늘/ : /정규장 잠정값/);
    assert.match(tooltip, own ? /오늘/ : /정규장 잠정값/);
    assert.doesNotMatch(tooltip, own ? /공급자 미확정/ : /우리 피드/);
    assert.match(tooltip, new RegExp(`${{ premarket: "프리마켓", regular: "정규장", after: "애프터마켓", daytime: "주간거래" }[session]}`));
    assert.doesNotMatch(tooltip, /권위 identity-/, "내부 권위 키는 사용자 문구에서 숨긴다");
    if (session === "after") assert.match(tooltip, /정규장 잠정값/);
    if (own) assert.match(tooltip, /지표 제외/);
    const current = { key: f.identityKey!, kind: f.kind, border: out.slot.style?.borderColor, tooltip, badge: badge.text };
    if (previous) {
      assert.notEqual(current.key, previous.key, session);
      assert.notEqual(current.tooltip, previous.tooltip, session);
      // premarket → regular and after → daytime switch the source and colour.
      if (session !== "after") {
        assert.notEqual(current.kind, previous.kind, session);
        assert.notEqual(current.badge, previous.badge, session);
      }
    }
    previous = current;
  }
});

test("N15-R3-5 after an inserted slot, N bars, zoom and line indicators never join across it", () => {
  const rows = official(60);
  // A real gap inside the official rows (evidence-unavailable) breaks lines.
  rows[45] = { ...rows[45], evidenceState: "unavailable" };
  const out = render(rows, ownF(D0 + DAY));
  assert.equal(out.total, 61);
  // N bars counts the display slot as one bar and ends on it.
  const range = deskVisibleLogicalRange(out.total, 10)!;
  assert.deepEqual(range, { from: 51, to: 62 });
  assert.equal(deskVisibleBarCount(range, out.total), 10);
  assert.equal(deskVisibleBarCount({ from: -3, to: 70 }, out.total), 61, "fit = official + slot");
  assert.equal(deskVisibleLogicalRange(out.total, 61), null);
  // Lines are drawn against the official rows only: no point at the slot, the
  // last point is the last official row, and the internal gap stays a break.
  const indicators = buildDeskIndicators(rows);
  const masked = indicators.ma5.map((value, index) => (index === 45 ? null : value));
  const segments = deskIndicatorSegments(out.indicatorRows, masked);
  assert.ok(segments.length >= 2, "gap inside official rows is not bridged");
  const times = segments.flat().map((point) => point.time);
  assert.ok(!times.includes(D0 + DAY), "no indicator value at the display slot");
  assert.equal(Math.max(...times), rows.at(-1)!.time);
  for (const series of Object.values(indicators)) {
    assert.equal((series as unknown[]).length, rows.length, "indicator arrays stay aligned with official rows");
  }
});

test("N15-R3-5 provider no-row/error and quote-seed capture time are shown as authority states", () => {
  for (const [reason, text] of [
    ["provider_error", /일봉 조회 오류/],
    ["provider_no_row", /일봉 값 없음/],
    ["quote_seed_error", /현재가 조회 오류/],
  ] as const) {
    const f = forming({ state: "unavailable", reason, bar: null });
    assert.match(sessionFormingBadge(f).text, text);
    assert.equal(sessionFormingBadge(f).tone, "muted");
    assert.equal(render(official(3), f).slot.status, "none");
  }
  // Warm-up rows exist, so the official indicators have a real basis date;
  // with too few rows there is none (never the display cell's date).
  assert.equal(render(official(3, true), providerF(official(3, true))).indicatorBasis.tradingDate, null);
  const rows = official(30, true);
  const seed = { ...providerF(rows, "quote_seed"), observedAt: Date.UTC(2026, 8, 9, 15, 33) / 1000 };
  const tooltip = sessionFormingTooltip(seed, render(rows, seed).indicatorBasis);
  assert.match(tooltip, /정규장 잠정값/);
  assert.match(tooltip, /수신 2026-09-09T15:33:00Z/);
  assert.match(tooltip, /지표 기준 2026-09-09/);
});

test("N15-R3-5 the panel passes the render data itself to the chart (not a text-only label)", () => {
  const panel = readFileSync(new URL("./DeskChartPanel.tsx", import.meta.url), "utf8");
  assert.match(panel, /deskFormingRender\(\{\s*rows,\s*forming: sessionFormingBar,/);
  assert.match(panel, /candleRef\.current\.setData\(formingRender\.candles as never\);/);
  assert.match(panel, /volumeRef\.current\.setData\(formingRender\.volumes as never\);/);
  assert.match(panel, /deskIndicatorSegments\(formingRender\.indicatorRows, values\)/);
  assert.match(panel, /applyVisibleBars\(formingRender\.total\);/);
  // Ticks go through the pure deskLiveTickUpdate, which refuses while a slot is drawn.
  assert.match(panel, /render: formingRenderRef\.current,/);
  assert.match(panel, /title=\{sessionFormingTooltip\(sessionFormingBar, formingRender\.indicatorBasis\)\}/);
  // R3-6b seams.
  for (const attr of ["slot-status", "slot-kind", "slot-color", "slot-border", "slot-wick"]) {
    assert.match(panel, new RegExp(`data-desk-forming-${attr}=`));
  }
  assert.match(panel, /data-desk-indicator-basis-date=/);
  // P3-c U9 + D29: combine paged history before display/indicators; preserve
  // the KRX toggle and use supplied indicators when no history is loaded.
  assert.match(panel, /const hasKrDailyView = presentation\.id === "kr" && timeframe === "D" && candleAxis === "J";/);
  assert.match(panel, /const combined = useMemo\(\(\) => normalizeCandleSeries\(\[\.\.\.historyRows, \.\.\.\(candles \?\? NO_CANDLES\)\]\)/);
  assert.match(panel, /const rows = useMemo\(\(\) => hasKrDailyView \? krDailyDisplay\(combined, krDailyView\) : combined,/);
  // Both markets now use official rows and the same gap policy after paging.
  assert.match(panel, /selectIndicatorBars\(historyOfficialRows\)/);
  assert.match(panel, /selectIndicatorBars\(officialCandles \?\? rows\)/);
  assert.match(panel, /const ind = useMemo\(\(\) => !indicatorsReady \|\| hasKrDailyView \|\| historyRows\.length[\s\S]*?projectChartIndicators\(indicatorInput, rows, deskIntervalMinutes\(timeframe\), indicatorsReady\)[\s\S]*?: indicators \?\? NO_INDICATORS,/);
  assert.equal(panel.match(/projectChartIndicators\(/g)?.length, 1);
  assert.match(panel, /deskFormingRender\(\{\s*rows,\s*forming: sessionFormingBar,\s*timeframe,\s*theme,\s*market: presentation\.id,\s*indicators: ind,/);
});

test("LIVE4-F1 J next-morning tick cannot repaint a prior provisional daily bar", () => {
  const rows: DeskCandle[] = [{time: Date.parse("2026-10-23T00:00:00Z") / 1000,
    open:100, high:110, low:90, close:105, volume:1000, unsettled:false, provisional:true}];
  const original = structuredClone(rows);
  const render = deskFormingRender({rows, forming:null, timeframe:"D", theme:"light", market:"kr"});
  assert.equal(render.indicatorBasis.includesUnsettled, true);
  assert.deepEqual(deskLiveTickUpdate({rows, held:null, render, policy:"server_authority", candleAxis:"J",
    deskChart:null, code:"005930", timeframe:"D", theme:"light", market:"kr",
    sample:{price:120, high:125, low:115, accVolume:20, tsSec:Date.parse("2026-10-26T00:00:00Z")/1000, axis:"J"}}), {kind:"none"});
  assert.deepEqual(rows, original);
});
