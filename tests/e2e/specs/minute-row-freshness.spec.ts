/** Browser value guard: stale and fresh minute rows keep distinct actual colors. */
import { readFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import type { Page } from "@playwright/test";

test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const asOf = Date.parse("2026-09-04T11:00:00Z") / 1000;
const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });

async function isolate(page: Page, serverMs: number) {
  // Controlled minute reads require the server time anchor from /auth/status.
  // Keep it on this scenario's synthetic clock; the generic login stub has none.
  await page.route("**/auth/status", route => {
    if (new URL(route.request().url()).pathname !== "/auth/status") return route.fallback();
    return route.fulfill(json({ configured: true, authenticated: true,
      time_anchor: { anchor_id: "a".repeat(32), server_ms: serverMs } }));
  });
  // Current desk resolves the actual exchange from the symbol catalog.
  await page.route("**/api/symbols/overseas/search?*", route => route.fulfill(json({ items: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] })));
  await page.route("**/api/markets/watchlists/overseas*", route => route.fulfill(json({
    status: "success", data: { market: "overseas", configured: true, count: 1,
      entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS", daytimeExchange: "BAQ",
        orderExchange: "NASD", productTypeCode: "512", sector: "Technology",
        realtimeKey: "AAPL", daytimeRealtimeKey: "RBAQAAPL" }] },
  })));
  await page.route("**/api/markets/watchlists/domestic*", route => route.fulfill(json({
    status: "success", data: { market: "domestic", configured: true, count: 1,
      entries: [{ code: "005930", name: "삼성전자", exchange: "kospi" }] },
  })));
  await page.route("**/api/markets/realtime/prices?*", route => {
    const url = new URL(route.request().url());
    const kr = (url.searchParams.get("codes") ?? "").includes("005930");
    return route.fulfill(json({ source: "n15-r1-synthetic", quotes: [kr
      ? { code: "005930", market: "kospi", feed_mode: url.searchParams.get("market") ?? "UN",
        price: 80000, change: 1000, change_pct: 1.25, trade_volume: 10,
        acc_volume: 1000, turnover: 80000000, open: 79000, high: 81000, low: 78500,
        trade_time: "100000", recv_ts: asOf * 1000, present: true }
      : { code: "AAPL", market: "US", price: 102, change: 2, change_pct: 2,
        trade_volume: 1, acc_volume: 1000, open: 100, high: 103, low: 99,
        session: "premarket", recv_ts: asOf * 1000, present: true }] }));
  });
}


test("N15-R1 오래된 prefix와 새 tail 분봉을 행별로 구별한다", async ({ page }, info) => {
  await page.clock.install({ time: new Date("2026-09-04T11:00:00Z") });
  await isolate(page, Date.parse("2026-09-04T11:00:00Z"));
  const fixture = JSON.parse(readFileSync(path.resolve(__dirname, "../../../apps/open-trading-api/strategy_builder/frontend/src/lib/api/fixtures/n13-u11-today.json"), "utf8"));
  const first = fixture.expected_slots[0];
  const last = fixture.candles.length - 1;
  const staleCount = Math.min(16, Math.floor(fixture.candles.length / 2));
  fixture.candles.forEach((candle: { stale: boolean; source_acquired_at: string }, index: number) => {
    candle.stale = index < staleCount;
    candle.source_acquired_at = index < staleCount ? "2026-09-04T00:00:00+00:00" : "2026-09-04T11:00:00Z";
  });
  fixture.provider_failure_reason = "page_cap";
  fixture.provider_retry_after = null;
  fixture.provider_prefix_retry_after = "2026-09-04T11:05:00Z";
  fixture.provider_missing_range = { start_ts: first.ts, end_ts_exclusive: first.ts_end };
  await page.route("**/api/markets/realtime/minute-candles/005930?*", route => route.fulfill(json(fixture)));
  await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
  if (info.project.name === "mobile-chromium") {
    await page.locator('button[data-desk-symbol="005930"]').click();
    await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
  } else {
    await expect(page.locator('[data-desk-selected-code="005930"]')).toBeVisible();
  }
  const regular = page.getByRole(info.project.name === "mobile-chromium" ? "tab" : "button", { name: "정규장", exact: true });
  // Webpack dev can expose server-rendered controls before React attaches events.
  await expect.poll(() => regular.evaluate(button =>
    Object.keys(button).some(key => key.startsWith("__reactFiber$")),
  )).toBe(true);
  await regular.click();
  // The intraday series lives in a separate desk tab from the main candle chart.
  await page.getByRole("button", { name: info.project.name === "mobile-chromium" ? "3분봉" : "당일 3분봉", exact: true }).click();
  // a632f05c dropped the stale line markers; stale bars stay marked on the volume rows below.
  const rows = page.getByTestId("today-volume");
  await expect(rows).toHaveCount(fixture.candles.length);
  await expect(page.getByTestId("today-volume-legend")).toContainText("오래된 분봉");
  await expect(page.getByTestId("today-volume-legend")).toContainText("새 분봉");
  await expect(rows.nth(0)).toHaveAttribute("data-today-bar-stale", "true");
  await expect(rows.nth(0)).toHaveClass(/ds-today-volume--stale/);
  await expect(rows.nth(staleCount - 1)).toHaveAttribute("data-today-bar-stale", "true");
  await expect(rows.nth(staleCount)).toHaveAttribute("data-today-bar-stale", "false");
  await expect(rows.nth(staleCount)).toHaveClass(/ds-today-volume--fresh/);
  await expect(rows.nth(last)).toHaveAttribute("data-today-bar-stale", "false");
  await expect(rows.nth(last)).toHaveClass(/ds-today-volume--fresh/);
  expect(await rows.nth(0).evaluate(el => getComputedStyle(el).backgroundColor)).not.toBe(
    await rows.nth(last).evaluate(el => getComputedStyle(el).backgroundColor));
  await expect(rows.nth(0)).toHaveAttribute("title", /오래된 분봉.*취득 2026-09-04T00:00:00\+00:00/);
  await expect(rows.nth(last)).not.toHaveAttribute("title", /오래된 분봉/);
  await expect(rows.nth(0)).toBeVisible();
  await expect(rows.nth(staleCount - 1)).toBeVisible();
  await expect(rows.nth(staleCount)).toBeVisible();
  await expect(rows.nth(last)).toBeVisible();
  await rows.nth(0).scrollIntoViewIfNeeded();
  await rows.nth(last).scrollIntoViewIfNeeded();
  await page.screenshot({ path: info.outputPath("n15-r1-stale-prefix-fresh-tail.png"), fullPage: true });
});
