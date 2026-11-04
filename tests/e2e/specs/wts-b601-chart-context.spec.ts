import { test, expect } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

test("B60-1: 종목·분봉 전환은 이전 OHLC와 말풍선을 지운다", async ({ page, isMobile }, testInfo) => {
  test.skip(Boolean(isMobile), "한 개 데스크톱 반례");
  await page.route("**/auth/status", route => new URL(route.request().url()).pathname === "/auth/status"
    ? route.fulfill({ json: { configured: true, authenticated: true,
      time_anchor: { anchor_id: "a".repeat(32), server_ms: Date.now() } } })
    : route.fallback());
  await page.route("**/api/markets/watchlists/domestic", route => route.fulfill({ json: {
    data: { configured: true, entries: [
      { code: "000660", name: "SK하이닉스", exchange: "kospi" },
      { code: "035420", name: "NAVER", exchange: "kospi" },
    ] },
  } }));
  await page.route("**/api/markets/realtime/stream?*", route => route.fulfill({
    contentType: "text/event-stream", body: `retry: 300\ndata: ${JSON.stringify({
      code: "000660", price: 1_309_000, feed_mode: "unified", present: true,
      recv_ts: Date.now(), trade_volume: 1, acc_volume: 1000,
    })}\n\n`,
  }));
  await page.route(/\/api\/markets\/realtime\/(minute|daily)-candles\//, route => {
    const url = new URL(route.request().url());
    const symbol = url.pathname.split("/").at(-1)!;
    const period = url.searchParams.get("period")!;
    const price = symbol === "000660" ? 1_300_000 : period === "30m" ? 160_000 : 170_000;
    return route.fulfill({ json: {
      stock_code: symbol, source: "fixture", venue: "unified", period,
      candles: Array.from({ length: 40 }, (_, i) => ({
        ts: Math.floor(Date.now() / 3600000) * 3600 - (39 - i) * 3600, o: price, h: price + 2000,
        l: price - 2000, c: price + 1000, v: 100 + i,
        finality: i === 39 ? "forming" : "final", capture_coverage: "complete",
      })),
      current_bar_state: "present", current_bar_finality: "forming",
      current_bar_capture_coverage: "complete", expected_source_axis: "U",
    } });
  });
  await page.goto(`${gateway}/trading/markets`);
  const chart = page.locator("[data-desk-chart-code]");
  const header = page.locator("[data-desk-chart-close]");
  const tip = page.locator("[data-desk-chart-crosshair]");
  const hover = async () => {
    const box = (await page.locator("[data-desk-chart-canvas]").boundingBox())!;
    await page.mouse.move(box.x + box.width * 0.6, box.y + 90);
    await expect(tip).toBeVisible();
  };
  await expect(chart).toHaveAttribute("data-desk-chart-code", "000660");
  await page.locator('[data-desk-timeframe-option="60m"]').click();
  await expect(header).toContainText("1,300,000");
  await expect(header).toHaveAttribute("data-desk-chart-live", "true");
  await hover();
  await page.screenshot({ path: testInfo.outputPath("a-hover.png") });
  await page.locator('button[data-desk-symbol="035420"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-code", "035420");
  await expect(header).toContainText("170,000");
  await page.screenshot({ path: testInfo.outputPath("b-selected.png") });
  await expect(tip).toBeHidden();
  await expect(tip).toHaveText("");
  await hover();
  await expect(tip).toContainText("170,000");
  await page.locator('[data-desk-timeframe-option="30m"]').click();
  await expect(header).toContainText("160,000");
  await page.screenshot({ path: testInfo.outputPath("b-30m.png") });
  await expect(tip).toBeHidden();
  await expect(tip).toHaveText("");
  await hover();
  await expect(tip).toContainText("160,000");
});
