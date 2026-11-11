import { mkdirSync } from "node:fs";
import path from "node:path";
import { test, expect } from "../support/n13-offline";

const output = process.env.N13_ARTIFACT_DIR!;
test.use({ video: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

test("WTS-QA4 shared chart and stock information use user-facing values", async ({ page, isMobile }, testInfo) => {
  test.setTimeout(90_000);
  const mutations: string[] = [];
  page.on("request", request => {
    if (request.method()==="POST" && new URL(request.url()).pathname==="/api/markets/realtime/minute-candles/cancel") { expect(request.postDataJSON().request_id).toMatch(/.+/); return; }
    if (!["GET", "HEAD"].includes(request.method())) mutations.push(request.method());
  });
  await page.addInitScript(() => localStorage.setItem("ds-theme", "light"));
  const candles = Array.from({ length: 100 }, (_, i) => ({
    ts: Date.parse("2026-01-01T00:00:00Z") / 1000 + i * 86400,
    o: 100 + i, h: 105 + i, l: 98 + i, c: 102 + i, v: 100, finality: "final",
  }));
  await page.route("**/api/markets/realtime/daily-candles/*", route => route.fulfill({ json: {
    stock_code: new URL(route.request().url()).pathname.split("/").at(-1), period: "D", venue: "unified",
    current_bar_state: "not_expected", expected_source_axis: "U", candles,
  } }));
  await page.route("**/api/markets/overseas/candles/*", route => route.fulfill({ json: {
    symbol: "AAPL", exchange: "NAS", period: "D", timezone: "America/New_York", session: "all",
    session_exact: true, current_bar_state: "not_expected", candles,
  } }));
  await page.route("**/api/trading-agents/reports/lookup?*", route => route.fulfill({ json: {
    items: [{ run_id: "qa4-report", analysis_date: "2026-11-05", signal: "Hold", thesis: { summary: "합성 분석 보고서" } }],
  } }));
  await page.route("**/api/context/**", route => {
    const panel = new URL(route.request().url()).pathname.split("/").at(-1);
    return route.fulfill({ json: { status: "ok", markdown: "", sources: [], meta: {
      ...(panel === "official" ? { filing_entries: [{ title: "공시", form: "10-K", link: "", source: "https://www.sec.gov/Archives/example.htm" }] } : {}),
      ...(panel === "reports" ? { report_entries: [{ title: "추천 추이", action_entries: [
        { broker: "period=2026-11-01", action: "", from_grade: "", to_grade: "" },
        { broker: "Example Research", action: "up", from_grade: "Hold", to_grade: "Buy", published_at: "2026-11-04" },
      ] }] } : {}),
    } } });
  });
  mkdirSync(path.join(output, "shots"), { recursive: true });
  for (const market of ["kr", "us"]) {
    await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets${market === "us" ? "/overseas-stock" : ""}`);
    if (isMobile) await page.locator("button[data-desk-symbol]").first().click();
    await expect(page.locator("[data-desk-chart-count]")).not.toHaveAttribute("data-desk-chart-count", "0");
    await expect(page.getByText(/저장 자료 확인 불가|보존 자료 없음|일부만 확인/)).toHaveCount(0);
    await page.screenshot({ path: path.join(output, "shots", `after-${market}-${testInfo.project.name}-chart.png`) });
    if (isMobile) {
      await page.getByRole("button", { name: "더보기", exact: true }).click();
      await page.getByRole("button", { name: "정보", exact: true }).click();
    } else await page.getByRole("button", { name: "종목 정보", exact: true }).click();
    const aiHead = page.locator(".ds-card-head").filter({ hasText: "AI 분석 보고서" });
    await expect(aiHead).toContainText("1건");
    await expect(page.getByText(/undefined 기준/)).toHaveCount(0);
    await expect(page.getByText("2999", { exact: true })).toHaveCount(0);
    await expect(page.getByRole("link", { name: "원문 열기", exact: true })).toHaveAttribute("href", "https://www.sec.gov/Archives/example.htm");
    await expect(page.getByText("period=2026-11-01", { exact: true })).toHaveCount(0);
    if (market === "us") await expect(page.getByText("상향 · Hold → Buy", { exact: true })).toBeVisible();
    await aiHead.scrollIntoViewIfNeeded();
    await page.screenshot({ path: path.join(output, "shots", `after-${market}-${testInfo.project.name}-info.png`) });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  }
  expect(mutations).toEqual([]);
});
