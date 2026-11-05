import { mkdirSync } from "node:fs";
import path from "node:path";
import { test, expect } from "../support/n13-offline";

test.use({ video: "off", trace: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

test("KR/US normalized chart view at 1440 light", async ({ page, isMobile }) => {
  test.skip(isMobile, "1440 desktop capture");
  await page.addInitScript(() => localStorage.setItem("ds-theme", "light"));
  await page.clock.setFixedTime(new Date("2026-11-05T02:25:00Z"));
  const candles = Array.from({ length: 100 }, (_, i) => ({
    ts: Date.UTC(2026, 6, 1) / 1000 + i * 86400,
    o: 100 + i, h: 105 + i, l: 98 + i, c: 102 + i, v: 100, finality: "final",
  }));
  await page.route("**/api/markets/realtime/daily-candles/*", route => route.fulfill({ json: {
    stock_code: "005930", period: "D", venue: "unified", source: "fixture",
    current_bar_state: "not_expected", current_bar_ts: null, candles,
  } }));
  await page.route("**/api/markets/overseas/candles/*", route => route.fulfill({ json: {
    symbol: "AAPL", exchange: "NAS", period: "D", timezone: "America/New_York",
    session: "all", session_exact: true, current_bar_state: "not_expected", candles,
  } }));
  const output = path.join(process.env.N13_ARTIFACT_DIR!, "shots");
  mkdirSync(output, { recursive: true });
  for (const [market, suffix] of [["kr", ""], ["us", "/overseas-stock"]]) {
    await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets${suffix}`);
    await expect(page.getByTestId("market-desk")).toBeVisible();
    await expect(page.locator("[data-desk-chart-count]")).toHaveAttribute("data-desk-chart-count", "100");
    await page.screenshot({ path: path.join(output, `${market}-1440-light.png`) });
  }
});
