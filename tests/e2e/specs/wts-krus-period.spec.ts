import { test, expect } from "../support/n13-offline";
import path from "node:path";

const base = process.env.WEB_GATEWAY_URL!;
const phase = process.env.WTS_PERIOD_PHASE ?? "after";
const day = Date.parse("2026-11-04T00:00:00Z") / 1000;
test.use({ video:"off", trace:"off", launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH} });
for (const market of ["kr", "us"] as const) {
  test(`period DTO ${market}: provisional history and empty today`, async ({page, isMobile}) => {
    await page.addInitScript(() => localStorage.setItem("ds-theme", "light"));
    const bars = [day - 86400, day].map((ts, i) => ({ts, o:100+i, h:104+i, l:99+i, c:102+i, v:1000,
      unsettled:false, provisional:true, finality:"provisional", local_date:i ? "20261104":"20261103",
      local_time:"", trading_date:i ? "2026-11-04":"2026-11-03", session:""}));
    const facts = {error:"", empty_reason:"", current_bar_state:"not_expected", current_bar_ts:null,
      current_bar_finality:"provisional", provider_finality:"provisional", current_bar_source:"provider",
      trading_date:"2026-11-04", live_leg_outcome:"skipped", skipped_reason:"historical_fixture"};
    await page.route("**/api/markets/realtime/daily-candles/*", r => r.fulfill({json:{...facts, candles:bars}}));
    await page.route("**/api/markets/overseas/candles/*", r => {
      const period = new URL(r.request().url()).searchParams.get("period") ?? "D";
      const candles = period.endsWith("m") ? [] : bars;
      return r.fulfill({json:{...facts, source:"period-fixture", symbol:"AAPL", exchange:"NAS", exchcd:"82", period,
        timezone:"America/New_York", session:"all", session_counts:{}, session_exact:true, bar_labeling:"interval_start",
        total_count:candles.length, count:candles.length, truncated:false, stale:false, candles}});
    });
    await page.goto(base + (market === "kr" ? "/trading/markets" : "/trading/markets/overseas-stock"));
    if (isMobile) await page.locator(`[data-desk-symbol="${market === "kr" ? "005930":"AAPL"}"]`).click();
    const chart = page.locator(`[data-desk-chart-code="${market === "kr" ? "005930":"AAPL"}"]`);
    await expect(chart).toHaveAttribute("data-desk-chart-count", "2");
    await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "D");
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    await page.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!, `${phase}-${market}-1440-light.png`)});
  });
}
