/** UC-2: server-owned D cell browser acceptance, with synthetic API only. */
import { mkdirSync } from "node:fs";
import path from "node:path";
import type { Page, Route } from "@playwright/test";
import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const day = (date: string) => Date.parse(`${date}T00:00:00Z`) / 1000;
const sec = (instant: string) => Date.parse(instant) / 1000;
const hash = (c: string) => c.repeat(64);
const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
type Session = "daytime" | "premarket" | "regular" | "after" | "closed" | "unknown";
type Cell = "own" | "provider" | "seed" | "paused" | "none" | "legacy";
type Scene = { name: string; session: Session; date: string; start: number; asOf: number; cell: Cell; key: string; value: number; official?: boolean; historyGapDays?: number };
const base = sec("2026-09-09T00:00:00Z");
const scene = (name: string, session: Session, date: string, start: number, asOf: number, cell: Cell, value: number, official = true): Scene =>
  ({ name, session, date, start, asOf, cell, key: `${date}:${session}:${start}`, value, official });
const frames = [
  scene("before-04", "daytime", "2026-09-09", base - 4 * 3600, base + 7 * 3600 + 59 * 60, "own", 111),
  scene("after-04", "premarket", "2026-09-09", base + 8 * 3600, base + 8 * 3600 + 60, "none", 0),
  scene("before-0930", "premarket", "2026-09-09", base + 8 * 3600, base + 13 * 3600 + 29 * 60, "own", 122),
  scene("after-0930", "regular", "2026-09-09", base + 13 * 3600 + 30 * 60, base + 13 * 3600 + 31 * 60, "none", 0),
  scene("before-16", "regular", "2026-09-09", base + 13 * 3600 + 30 * 60, base + 19 * 3600 + 59 * 60, "provider", 133),
  scene("after-16", "after", "2026-09-09", base + 20 * 3600, base + 20 * 3600 + 60, "none", 0),
  scene("before-20", "after", "2026-09-09", base + 20 * 3600, base + 23 * 3600 + 59 * 60, "seed", 144),
  scene("after-20", "daytime", "2026-09-10", base + 24 * 3600, base + 24 * 3600 + 60, "none", 0),
] as const;

function block(s: Scene) {
  const provider = s.cell === "provider" || s.cell === "seed";
  const own = s.cell === "own" || s.cell === "paused";
  const active = s.session !== "closed" && s.session !== "unknown";
  const prefixEnd = s.cell === "paused" ? s.start + 20 * 60 : s.asOf;
  return {
    contract: "uc2_session_forming_v1", gateway_contract: "uc2_session_forming_v1",
    served_at: s.asOf, served_at_ms: s.asOf * 1000, schema_version: 1,
    identity: { schema: 1, symbol: "AAPL", period: "D", trading_date: s.date,
      session_code: s.session, session_start_ts: active ? s.start : null, authority_generation: hash("a") },
    identity_key: s.key, discard_previous: true, as_of: s.asOf, request_generation: s.asOf,
    active_session: active ? s.session : null, session_state: active ? "open" : s.session,
    trading_date: s.date, next_boundary_ts: s.asOf + 3600, attachment: active ? "eligible" : "ineligible",
    forming_bar: s.cell === "none" || s.cell === "legacy" ? null : {
      time: day(s.date), open: s.value - 1, high: s.value + 2, low: s.value - 2, close: s.value, volume: 17,
    },
    state: s.cell === "paused" ? "supply_paused" : s.cell === "none" ? "unavailable" : "forming",
    reason: s.cell === "paused" ? "last_observed_prefix" : s.cell === "none" ? "evidence_unavailable_not_fetched"
      : s.cell === "seed" ? "quote_seed_provisional" : provider ? "provider_unsettled" : "api_observed",
    bar_kind: provider ? (s.cell === "seed" ? "quote_seed" : "provider_unsettled") : own ? "own_feed_aggregate" : null,
    price_basis: provider ? "official_regular" : own ? "raw" : null,
    window_start: s.start, window_end: prefixEnd,
    observed_one_minute_count: own ? 20 : null, verified_no_trade_count: own ? 0 : null,
    required_prefix_count: own ? 20 : null, evidence_generation: own ? "evidence-r36b" : null,
    data_as_of: null,
    data_as_of_reason: "provider_asof_unknown",
    observed_at: s.asOf, valid_until: s.asOf + 600, retry_at: s.asOf + 600,
    calendar_generation: "calendar-r36b", slot_generation: "slot-r36b", diagnostics: null,
    supply: { source: provider ? (s.cell === "seed" ? "quote_seed" : "g3204") : own ? "g3203" : null,
      state: s.cell === "paused" ? "supply_unavailable" : "unknown",
      reason: s.cell === "paused" ? "synthetic_policy_gap" : null, window_id: s.cell === "paused" ? "gap-r36b" : null,
      window_start: s.cell === "paused" ? prefixEnd : null, window_end: s.cell === "paused" ? s.asOf : null,
      policy_revision: s.cell === "paused" ? "r36b-fixture" : null },
  };
}

function candles(s: Scene, period: string, formingRequested: boolean) {
  const daily = period === "D";
  const history = s.official === false ? [] : Array.from({ length: 30 }, (_, index) => {
    const ts = day(s.date) - (30 - index + (s.historyGapDays ?? 0)) * 86400;
    return { ts, local_date: new Date(ts * 1000).toISOString().slice(0, 10).replaceAll("-", ""), local_time: "",
      trading_date: new Date(ts * 1000).toISOString().slice(0, 10), session: "regular",
      o: 100, h: 105, l: 98, c: 102, v: 1000, amount: 102000, finality: "final" };
  });
  // A provider F is the official unsettled current row. Own F is a separate display overlay.
  if (daily && (s.cell === "provider" || s.cell === "seed") && s.official !== false) history.push({
    ts: day(s.date), local_date: s.date.replaceAll("-", ""), local_time: "", trading_date: s.date,
    session: "regular", o: s.value - 1, h: s.value + 2, l: s.value - 2, c: s.value,
    v: 17, amount: s.value * 17, finality: "forming",
  });
  const bars = daily ? history : history.slice(-3);
  const result: Record<string, unknown> = {
    source: "n15-r36b-synthetic", symbol: "AAPL", exchange: "NAS", exchcd: "82", period,
    timezone: "America/New_York", session: "all", session_counts: { regular: bars.length },
    session_exact: true, bar_labeling: "interval_start", total_count: bars.length,
    truncated: false, stale: false, error: "", empty_reason: "", count: bars.length,
    current_bar_state: bars.length ? "present" : "not_expected", current_bar_ts: bars.at(-1)?.ts ?? null,
    expected_bucket: s.date, state_as_of: new Date(s.asOf * 1000).toISOString(),
    retry_at: new Date((s.asOf + 600) * 1000).toISOString(), current_bar_source: "n15-r36b-synthetic",
    trading_date: s.date, expected_source_axis: "official_regular", live_leg_outcome: bars.length ? "bars" : "no_row",
    live_leg_rows: bars.length, current_bar_finality: daily && (s.cell === "provider" || s.cell === "seed") ? "forming" : "final",
    // Force a new authoritative D response on each transition in this mock.
    cache: { expires_at: s.asOf - 1, client_ttl_sec: 1 }, candles: bars,
  };
  if (daily && formingRequested && s.cell !== "legacy") result.session_forming = block(s);
  return result;
}

async function mount(page: Page, get: () => Scene, onRequest?: (route: Route, s: Scene) => Promise<boolean>) {
  await page.route("**/api/markets/overseas/session-authority?*", route => route.fulfill(json({
    schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "verified_open",
    as_of: get().asOf, valid_until: get().asOf + 30, active_session: get().session,
    trading_date: get().date, session_start_ts: get().start, calendar_state: "confirmed_open",
    basis: "confirmed", slot_generation: hash("c"), calendar_generation: hash("d"), authority_generation: hash("e"),
  })));
  await page.route("**/api/markets/overseas/candles/*", async route => {
    const s = get();
    if (onRequest && await onRequest(route, s)) return;
    const u = new URL(route.request().url());
    await route.fulfill(json(candles(s, u.searchParams.get("period") ?? "D", u.searchParams.has("forming"))));
  });
}

async function open(page: Page, mobile: boolean) {
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  if (mobile) {
    const symbol = page.locator("button[data-desk-symbol]").first();
    await expect(symbol).toBeVisible();
    await symbol.click();
  }
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  await expect(chart).toBeVisible();
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "D");
  return chart;
}

async function reenterD(page: Page) {
  await page.locator('[data-desk-timeframe-option="W"]').click();
  await expect(page.locator('[data-desk-chart-code="AAPL"]')).toHaveAttribute("data-desk-chart-timeframe", "W");
  await page.locator('[data-desk-timeframe-option="D"]').click();
}

async function pollD(page: Page) {
  // UC-4 checks the focused US chart every 3 minutes. Keep D mounted so the new
  // identity must replace the previous F in the same React/chart instance.
  await page.clock.fastForward(181_000);
}

async function shot(page: Page, info: { project: { name: string } }, name: string) {
  const filename = path.join(process.env.N13_ARTIFACT_DIR!, "uc2-shots", info.project.name, `${name}.png`);
  mkdirSync(path.dirname(filename), { recursive: true });
  await page.screenshot({ path: filename, fullPage: true });
}

async function mockQuoteStream(page: Page) {
  await page.addInitScript(() => {
    const Native = window.EventSource;
    const quoteSources: MockQuoteSource[] = [];
    class MockQuoteSource extends EventTarget {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      readonly CONNECTING = 0; readonly OPEN = 1; readonly CLOSED = 2;
      readyState = 1;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      onmessage: ((event: MessageEvent) => void) | null = null;
      constructor(url: string | URL, init?: EventSourceInit) {
        super();
        if (!String(url).includes("/api/markets/realtime/stream")) {
          return new Native(url, init) as unknown as MockQuoteSource;
        }
        quoteSources.push(this);
      }
      close() { this.readyState = 2; }
      emit(frame: unknown) { this.onmessage?.(new MessageEvent("message", { data: JSON.stringify(frame) })); }
    }
    Object.defineProperty(window, "EventSource", { value: MockQuoteSource });
    (window as Window & { __n15QuoteMock?: { count: () => number; emit: (frame: unknown) => void } }).__n15QuoteMock = {
      count: () => quoteSources.filter(source => source.readyState === 1).length,
      emit: frame => quoteSources.filter(source => source.readyState === 1).forEach(source => source.emit(frame)),
    };
  });
}

async function regularTick(page: Page, price: number) {
  await expect.poll(() => page.evaluate(() =>
    (window as Window & { __n15QuoteMock?: { count: () => number } }).__n15QuoteMock?.count() ?? 0,
  )).toBeGreaterThan(0);
  await page.evaluate(price => {
    const frame = {
      code: "AAPL", market: "us-nasdaq", feed_mode: "unified", price, change: 1, change_pct: 1,
      trade_volume: 1, acc_volume: 1000, open: price - 1, high: price + 1, low: price - 2,
      date: "20260909", trade_time: "153100", kor_date: "20260910", kor_time: "043100",
      tz: "America/New_York", session_code: "regular", session: "정규장",
      recv_ts: Date.parse("2026-09-09T19:31:00Z"), present: true,
    };
    (window as Window & { __n15QuoteMock?: { emit: (frame: unknown) => void } }).__n15QuoteMock?.emit(frame);
  }, price);
}

test("R3-6b four boundaries, midnight, 20:00, closed, pause and empty official history", async ({ page, isMobile }, info) => {
  await page.clock.setFixedTime(new Date("2040-01-01T00:00:00Z")); // browser clock deliberately disagrees
  let current: Scene = frames[0];
  await mount(page, () => current);
  const chart = await open(page, Boolean(isMobile));
  const badge = page.locator("[data-desk-session-forming]");
  await expect(chart).toHaveAttribute("data-desk-session-forming-identity", current.key);
  await expect(chart).toHaveAttribute("data-desk-forming-slot-kind", "own_feed_aggregate");
  await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "appended");
  await shot(page, info, "daytime-before-04");
  for (let i = 0; i < frames.length; i += 2) {
    const before = frames[i];
    const oldColor = await chart.getAttribute("data-desk-forming-slot-color");
    const oldSource = await badge.getAttribute("data-desk-session-forming-source");
    current = frames[i + 1];
    await pollD(page);
    await expect(chart).toHaveAttribute("data-desk-session-forming-identity", current.key);
    await expect(chart).toHaveAttribute("data-desk-session-forming-state", "unavailable");
    await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "none");
    await expect(chart).toHaveAttribute("data-desk-forming-slot-color", "");
    await expect(badge).toHaveAttribute("data-desk-session-forming-source", "");
    expect(current.key, `${before.name} identity`).not.toBe(before.key);
    expect(oldColor).toBeTruthy();
    expect(oldSource).toBeTruthy();
    await shot(page, info, current.name);
    if (i + 2 < frames.length) {
      current = frames[i + 2];
      await pollD(page);
      await expect(chart).toHaveAttribute("data-desk-session-forming-identity", current.key);
      await expect(chart).toHaveAttribute("data-desk-session-forming-state", "available");
      await expect(badge).toHaveAttribute("data-desk-session-forming-source",
        current.cell === "provider" ? "g3204" : current.cell === "seed" ? "quote_seed" : "g3203");
      await expect(chart).not.toHaveAttribute("data-desk-forming-slot-color", "");
    }
  }
  // 20:00 starts the next trading date; ET midnight within daytime does not.
  const after20 = current;
  current = scene("daytime-midnight", "daytime", "2026-09-10", after20.start, base + 29 * 3600, "own", 155);
  await pollD(page);
  await expect(chart).toHaveAttribute("data-desk-session-forming-identity", after20.key);
  await expect(chart).toHaveAttribute("data-desk-forming-slot-time", String(day("2026-09-10")));
  await expect(badge).toHaveAttribute("data-desk-session-forming-source", "g3203");
  await expect(chart).not.toHaveAttribute("data-desk-forming-slot-color", "");
  await shot(page, info, "daytime-midnight-same-identity");
  current = scene("supply-paused", "daytime", "2026-09-10", after20.start, base + 30 * 3600, "paused", 155);
  await pollD(page);
  await expect(chart).toHaveAttribute("data-desk-session-forming-state", "supply_paused");
  await expect(chart).toHaveAttribute("data-desk-forming-slot-kind", "paused_prefix");
  await expect(badge).toHaveAttribute("data-desk-session-forming-tone", "muted");
  await expect(badge).toHaveAttribute("data-desk-session-forming-prefix-end", String(after20.start + 1200));
  await expect(badge).toContainText("시세 수신 중단 · 마지막 수신값");
  await shot(page, info, "supply-paused");
  current = scene("closed", "closed", "2026-09-10", base + 31 * 3600, base + 31 * 3600, "none", 0);
  await pollD(page);
  await expect(chart).toHaveAttribute("data-desk-session-forming-identity", current.key);
  await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "none");
  await shot(page, info, "closed-cleared");
  current = scene("own-no-official", "premarket", "2026-09-11", base + 56 * 3600, base + 57 * 3600, "own", 166, false);
  await pollD(page);
  await expect(chart).toHaveAttribute("data-desk-render-total", "1");
  await expect(page.locator("[data-desk-official-history-empty]")).toBeVisible();
  await expect(page.locator("[data-desk-chart-empty]")).toHaveCount(0);
  await shot(page, info, "own-without-official-history");
});

test("R3-6b regular/after provider and seed keep source style; legacy and non-D have no F", async ({ page, isMobile }, info) => {
  let current = scene("regular-provider", "regular", "2026-09-09", base + 13 * 3600 + 1800, base + 15 * 3600, "provider", 177);
  await page.clock.setFixedTime(new Date(current.asOf * 1000));
  await mockQuoteStream(page);
  let requests: string[] = [];
  await mount(page, () => current, async route => {
    const query = new URL(route.request().url()).searchParams;
    requests.push(`${query.get("period") ?? "D"}:${query.get("forming") ?? "none"}`);
    return false;
  });
  const chart = await open(page, Boolean(isMobile));
  const badge = page.locator("[data-desk-session-forming]");
  await expect(chart).toHaveAttribute("data-desk-forming-slot-kind", "provider_unsettled");
  await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "styled_existing");
  await expect(badge).toHaveAttribute("data-desk-session-forming-source", "g3204");
  const providerColor = await chart.getAttribute("data-desk-forming-slot-color");
  await regularTick(page, current.value + 1);
  const canvas = page.locator("[data-desk-chart-canvas]");
  await expect(canvas).toHaveAttribute("data-desk-last-live-slot-kind", "provider_unsettled");
  await expect(canvas).toHaveAttribute("data-desk-last-live-slot-color", providerColor ?? "");
  await shot(page, info, "regular-provider");
  // A regular-axis tick after the D arrives keeps the provider's chart datum style.
  current = scene("regular-seed", "regular", "2026-09-09", base + 13 * 3600 + 1800, base + 15 * 3600 + 20 * 60, "seed", 188);
  await reenterD(page);
  await expect(chart).toHaveAttribute("data-desk-forming-slot-kind", "quote_seed");
  await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "styled_existing");
  await expect(badge).toHaveAttribute("data-desk-session-forming-source", "quote_seed");
  await expect(chart).not.toHaveAttribute("data-desk-forming-slot-color", providerColor ?? "");
  await regularTick(page, current.value + 1);
  await expect(canvas).toHaveAttribute("data-desk-last-live-slot-kind", "quote_seed");
  await expect(canvas).toHaveAttribute("data-desk-last-live-slot-color", await chart.getAttribute("data-desk-forming-slot-color") ?? "");
  await shot(page, info, "regular-quote-seed-after-tick");
  current = scene("after-seed", "after", "2026-09-09", base + 20 * 3600, base + 21 * 3600, "seed", 189);
  await open(page, Boolean(isMobile));
  await expect(chart).toHaveAttribute("data-desk-session-forming-identity", current.key);
  await expect(badge).toHaveAttribute("data-desk-session-forming-session", "after");
  await expect(badge).toContainText("오늘 · 정규장 잠정값");
  await shot(page, info, "after-quote-seed");
  current = scene("legacy", "regular", "2026-09-10", base + 37 * 3600, base + 38 * 3600, "legacy", 0);
  await open(page, Boolean(isMobile));
  await expect(chart).toHaveAttribute("data-desk-session-forming-state", "unavailable");
  await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "none");
  await shot(page, info, "legacy-server");
  requests = [];
  await page.locator('[data-desk-timeframe-option="W"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "W");
  await expect(chart).toHaveAttribute("data-desk-session-forming-identity", "");
  await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "none");
  expect(requests).toContain("W:none");
  await shot(page, info, "D-not-entered-W");
});

test("R3-6b a late old D reply cannot restore a retired cell", async ({ page, isMobile }, info) => {
  await page.clock.setFixedTime(new Date("2040-01-01T00:00:00Z"));
  const old = scene("late-old", "regular", "2026-09-09", base + 13 * 3600 + 1800, base + 17 * 3600, "provider", 199);
  let current = old;
  let releaseOld: (() => void) | undefined;
  let firstD = true;
  await mount(page, () => current, async route => {
    const u = new URL(route.request().url());
    if (u.searchParams.get("period") !== "D" || !firstD) return false;
    firstD = false;
    await new Promise<void>(resolve => { releaseOld = resolve; });
    try { await route.fulfill(json(candles(old, "D", true))); } catch { /* request generation cancelled it */ }
    return true;
  });
  const chart = await open(page, Boolean(isMobile));
  await expect.poll(() => firstD).toBe(false);
  current = scene("new-after", "after", "2026-09-09", base + 20 * 3600, base + 21 * 3600, "seed", 211);
  await page.locator('[data-desk-timeframe-option="W"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "W");
  releaseOld?.();
  await expect(chart).toHaveAttribute("data-desk-session-forming-identity", "");
  await page.locator('[data-desk-timeframe-option="D"]').click();
  await expect(chart).toHaveAttribute("data-desk-session-forming-identity", current.key);
  await expect(chart).toHaveAttribute("data-desk-forming-slot-kind", "quote_seed");
  await shot(page, info, "late-old-reply-rejected");
});

test("R3-6b D own and retained prefix slots preserve N bars, zoom and official MA/RSI boundaries", async ({ page, isMobile }, info) => {
  await page.clock.setFixedTime(new Date("2040-01-01T00:00:00Z"));
  const start = base - 4 * 3600;
  let current: Scene = {
    ...scene("gap-no-F", "daytime", "2026-09-09", start, base + 7 * 3600, "none", 0),
    historyGapDays: 3,
  };
  await mount(page, () => current);
  const chart = await open(page, Boolean(isMobile));
  const canvas = page.locator("[data-desk-chart-canvas]");
  const input = page.getByRole("spinbutton", { name: "최근 N봉만 표시" });
  const fTime = day(current.date);
  const lastOfficial = fTime - 4 * 86400;
  const consumption = async () => {
    const [rawRange, rawMa5, rawRsi] = await Promise.all([
      canvas.getAttribute("data-desk-visible-logical-range"),
      canvas.getAttribute("data-desk-ma5-rendered-segments"),
      canvas.getAttribute("data-desk-rsi-rendered-segments"),
    ]);
    expect(rawRange).toBeTruthy();
    expect(rawMa5).toBeTruthy();
    expect(rawRsi).toBeTruthy();
    return {
      range: JSON.parse(rawRange!) as { from: number; to: number },
      ma5: JSON.parse(rawMa5!) as { time: number; value: number }[][],
      rsi: JSON.parse(rawRsi!) as { time: number; value: number }[][],
    };
  };
  const visibleCount = (range: { from: number; to: number }, total: number) =>
    Math.min(total - 1, Math.round(range.to)) - Math.max(0, Math.round(range.from)) + 1;
  const assertOfficialLines = (lines: Awaited<ReturnType<typeof consumption>>) => {
    for (const [name, segments] of [["MA5", lines.ma5], ["RSI14", lines.rsi]] as const) {
      const points = segments.flat();
      expect(points.length, `${name} must reach the rendered chart`).toBeGreaterThan(2);
      expect(points.at(-1)?.time, `${name} last official point`).toBe(lastOfficial);
      expect(points.every((point) => point.time <= lastOfficial), `${name} must not cross the unproved dates or F`).toBe(true);
      expect(segments.every((segment) => segment.every((point) => point.time !== fTime))).toBe(true);
    }
  };

  await expect(chart).toHaveAttribute("data-desk-render-total", "30");
  await input.fill("8");
  await input.press("Enter");
  await expect(input).toHaveValue("8");
  await expect.poll(async () => (await consumption()).range.from).toBe(22);
  const baseline = await consumption();
  expect(visibleCount(baseline.range, 30)).toBe(8);
  expect(Math.round(baseline.range.to)).toBe(29); // UC5: no future blank margin
  assertOfficialLines(baseline);
  await shot(page, info, "D-gap-no-F-N8");

  current = { ...current, name: "gap-own-F", cell: "own", value: 171, asOf: current.asOf + 61 };
  await pollD(page);
  await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "appended");
  await expect(chart).toHaveAttribute("data-desk-forming-slot-kind", "own_feed_aggregate");
  await expect(chart).toHaveAttribute("data-desk-render-total", "31");
  await expect(input).toHaveValue("8");
  await expect.poll(async () => (await consumption()).range.from).toBe(23);
  const own = await consumption();
  expect(visibleCount(own.range, 31)).toBe(8);
  expect(Math.round(own.range.to)).toBe(30);
  expect(own.ma5).toEqual(baseline.ma5);
  expect(own.rsi).toEqual(baseline.rsi);
  assertOfficialLines(own);
  await shot(page, info, "D-gap-own-F-N8");

  const viewport = page.locator("[data-desk-chart-viewport]");
  // A focused N editor deliberately keeps its text while the chart is zoomed.
  // End editing before observing the viewport's reverse synchronization.
  await input.blur();
  if (isMobile) await viewport.scrollIntoViewIfNeeded();
  const bounds = await viewport.boundingBox();
  expect(bounds).not.toBeNull();
  // The mobile chart can be wider/taller than the visible device viewport.
  const screen = page.viewportSize();
  const centerX = isMobile
    ? Math.max(100, Math.min(screen!.width - 100, bounds!.x + bounds!.width * 0.5))
    : bounds!.x + bounds!.width * 0.6;
  const centerY = isMobile
    ? Math.max(100, Math.min(screen!.height - 100, bounds!.y + bounds!.height * 0.45))
    : bounds!.y + bounds!.height * 0.45;
  if (isMobile) {
    // Mobile Chromium uses touch scale; a mouse wheel is ignored in that mode.
    const cdp = await page.context().newCDPSession(page);
    const fingers = (distance: number) => [
      { x: centerX - distance, y: centerY, id: 1 },
      { x: centerX + distance, y: centerY, id: 2 },
    ];
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: fingers(25) });
    for (const distance of [35, 50, 70, 90]) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: fingers(distance) });
      await page.waitForTimeout(25);
    }
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await cdp.detach();
  } else {
    await page.mouse.move(centerX, centerY);
    // One clamped wheel event can shrink the fractional range without
    // crossing an integer bar boundary. Two events make the zoom observable.
    await page.mouse.wheel(0, -500);
    await page.waitForTimeout(100);
    await page.mouse.wheel(0, -500);
  }
  await page.waitForTimeout(500);
  await info.attach("zoom-geometry", { body: JSON.stringify({ bounds, centerX, centerY, screen,
    range: (await consumption()).range, input: await input.inputValue(),
    target: await page.evaluate(({x,y}) => ({ hit: document.elementFromPoint(x,y)?.outerHTML.slice(0,300), active: document.activeElement?.outerHTML.slice(0,200) }), {x:centerX,y:centerY}) }), contentType:"application/json" });
  await expect.poll(async () => Number(await input.inputValue())).toBeLessThan(8);
  const zoomBars = Number(await input.inputValue());
  const zoomed = await consumption();
  expect(visibleCount(zoomed.range, 31)).toBe(zoomBars);
  assertOfficialLines(zoomed);
  await shot(page, info, "D-gap-own-F-zoom");

  current = { ...current, name: "gap-retained-prefix", cell: "paused", value: 179, asOf: current.asOf + 61 };
  await pollD(page);
  await expect(chart).toHaveAttribute("data-desk-forming-slot-kind", "paused_prefix");
  await expect(chart).toHaveAttribute("data-desk-render-total", "31");
  await expect(input).toHaveValue(String(zoomBars));
  const prefix = await consumption();
  expect(visibleCount(prefix.range, 31)).toBe(zoomBars);
  expect(Math.round(prefix.range.from)).toBe(Math.round(zoomed.range.from));
  expect(Math.round(prefix.range.to)).toBe(Math.round(zoomed.range.to));
  expect(prefix.ma5).toEqual(baseline.ma5);
  expect(prefix.rsi).toEqual(baseline.rsi);
  assertOfficialLines(prefix);
  await shot(page, info, "D-gap-retained-prefix-zoom");

  current = { ...current, name: "gap-F-removed", cell: "none", value: 0, asOf: current.asOf + 61 };
  await pollD(page);
  await expect(chart).toHaveAttribute("data-desk-forming-slot-status", "none");
  await expect(chart).toHaveAttribute("data-desk-render-total", "30");
  await expect(input).toHaveValue(String(zoomBars));
  await expect.poll(async () => visibleCount((await consumption()).range, 30)).toBe(zoomBars);
  const removed = await consumption();
  // A zoom away from the tail keeps its viewed dates. A tail view keeps N
  // when removing the last display slot; its right margin follows that tail.
  expect(Math.round(removed.range.from)).toBe(Math.round(zoomed.range.to) >= 30 ? 30 - zoomBars : Math.round(prefix.range.from));
  expect(Math.round(removed.range.to)).toBe(Math.round(zoomed.range.to) >= 30 ? 29 : Math.round(prefix.range.to));
  expect(removed.ma5).toEqual(baseline.ma5);
  expect(removed.rsi).toEqual(baseline.rsi);
  assertOfficialLines(removed);
  await shot(page, info, "D-gap-F-removed-zoom");
  await info.attach("n15-r36b-D-chart-consumption", {
    body: JSON.stringify({ lastOfficial, fTime, baseline, own, zoomed, prefix, removed, zoomBars }, null, 2),
    contentType: "application/json",
  });
});
