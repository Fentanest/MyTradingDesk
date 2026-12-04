import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test, expect } from "../support/n13-offline";

test.use({ video: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

test("KR minute history paints eight 3.2-second pages with one past-history status", async ({ page, isMobile }) => {
  test.setTimeout(90_000);
  const output = process.env.N13_ARTIFACT_DIR!;
  mkdirSync(output, { recursive: true });
  // Fix market dates while keeping browser frames and fixture delays on real time.
  await page.clock.setFixedTime(new Date("2026-11-20T07:00:00Z"));
  const rows: { ts: number; open: number; high: number; low: number; close: number; volume: number }[] = [];
  const start = Date.parse("2026-11-02T00:00:00Z") / 1000;
  for (let day = 0; rows.length < 4_000; day++) {
    if (day % 7 >= 5) continue;
    for (let minute = 0; minute < 360 && rows.length < 4_000; minute++) {
      const price = 70_000 + rows.length % 11 * 100;
      rows.push({ ts: start + day * 86_400 + minute * 60, open: price, high: price, low: price, close: price, volume: 5 });
    }
  }
  const authority = rows.at(-1)!.ts + 60;
  const token = (revision: number) => revision.toString(16).padStart(64, "a");
  const pages: { revision: number; started: number; deadline: number; served?: number; displayed?: number; statuses?: number }[] = [];
  let requestID: string | null = null, generation: string | null = null, scope: string | null = null;

  await page.route("**/auth/status", route => route.fulfill({ json: { configured: true, authenticated: true } }));
  await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets`);
  if (isMobile) await page.locator('[data-desk-symbol="005930"]').click();
  await page.locator('[data-desk-timeframe-option="D"]').click();
  await expect(page.locator('[data-desk-chart-code="005930"][data-desk-chart-timeframe="D"]')).toBeAttached();

  await page.route("**/api/markets/realtime/minute-candles/005930?*", async route => {
    const url = new URL(route.request().url());
    const q = url.searchParams;
    if (q.get("period") !== "1m" || q.get("acquisition") !== "first_page_v1") return route.fallback();
    const revision = pages.length + 1;
    const started = performance.now();
    const deadline = Date.now() + 20_000;
    const record = { revision, started, deadline, served: 0 };
    pages.push(record);
    requestID ??= q.get("request_id");
    generation ??= q.get("request_generation");
    expect(requestID).toBeTruthy();
    expect(generation).toMatch(/^\d+$/);
    expect(q.get("request_id")).toBe(requestID);
    expect(q.get("request_generation")).toBe(generation);
    expect(q.get("continuation")).toBe(revision === 1 ? null : token(revision - 1));
    const market = q.get("market") as "J" | "NX" | "UN";
    const venue = { J: "krx", NX: "nxt", UN: "unified" }[market];
    expect(venue).toBeTruthy();
    expect(q.get("limit")).toBe("4000");
    const inputScope = `${url.pathname}|${market}|${q.get("period")}|${q.get("limit")}`;
    scope ??= inputScope;
    expect(inputScope).toBe(scope);
    expect(revision).toBeLessThanOrEqual(8);
    const finished = revision === 8;
    const received = rows.slice(-revision * 500);
    await new Promise<void>(resolve => setTimeout(resolve, 3_200));
    record.served = performance.now();
    await route.fulfill({ json: {
      source: "history-cache:KIS", venue, period: "1m", current_bar_state: "not_expected",
      candles: finished ? received.map(row => ({ ts: row.ts, o: row.open, h: row.high, l: row.low, c: row.close, v: row.volume, finality: "final" })) : [],
      chart_acquisition: {
        contract: "minute_first_page_v1", state: finished ? "finished" : "partial", acquisition_id: "wts-eight-pages",
        revision, continuation: finished ? null : token(revision), deadline_ms: deadline, api_authority_before: authority,
        request_generation: Number(generation), provider_calls_total: revision,
        display_rows: finished ? [] : received, complete: finished, pagination_complete: finished,
      },
    } });
  });

  const viewport = page.viewportSize()!;
  // The real first-window policy adds 1440 warmup bars to one visible bar per 6px.
  // Start a 4000-bar request, then restore the ordinary desktop size for viewing it.
  await page.setViewportSize({ ...viewport, width: (4_000 - 1_440) * 6 });
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect.poll(() => pages.length).toBe(1);
  await page.setViewportSize(viewport);
  const chart = page.locator('[data-desk-chart-code="005930"][data-desk-chart-timeframe="1m"]');
  const progress = chart.getByRole("status").filter({ hasText: "과거 구간 받는 중" });
  for (let revision = 1; revision <= 8; revision++) {
    const count = revision * 500;
    await expect(chart).toHaveAttribute("data-desk-chart-count", String(count));
    await expect(chart.getByText(new RegExp(`^${count.toLocaleString("ko-KR")}봉 .*과거 시세`))).toBeVisible();
    await expect(progress).toHaveCount(revision < 8 ? 1 : 0);
    await expect(chart.locator('[data-desk-chart-degraded="failed"]')).toHaveCount(0);
    if (revision < 8) await expect(progress).toBeVisible();
    pages[revision - 1].displayed = performance.now();
    pages[revision - 1].statuses = await progress.count();
    if (revision === 1 || revision === 8) await page.screenshot({ path: path.join(output, `page-${revision}.png`) });
  }
  await expect(chart).toHaveAttribute("data-desk-official-count", "4000");
  expect(pages).toHaveLength(8);
  for (const [index, page] of pages.entries()) {
    expect(page.served! - page.started).toBeGreaterThanOrEqual(3_200);
    if (index > 0) expect(page.deadline).toBeGreaterThan(pages[index - 1].deadline);
  }
  expect(pages[0].displayed! - pages[0].started).toBeLessThan(20_000);
  expect(pages[7].displayed! - pages[0].started).toBeGreaterThan(25_600);
  writeFileSync(path.join(output, "page-progress.json"), JSON.stringify(pages, null, 2) + "\n");
});
