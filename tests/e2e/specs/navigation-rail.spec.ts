import { mkdirSync } from "node:fs";
import path from "node:path";
import { expect, test, type Page } from "../support/authenticated";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";
const screenshotRoot = path.resolve(
  process.env.TRACK_F_SCREENSHOT_DIR ?? "test-results/track-f-navigation",
);

const routes = [
  { id: "market-kr", path: "/trading/markets", label: "국장 데스크" },
  { id: "market-us", path: "/trading/markets/overseas-stock", label: "미장 데스크" },
  { id: "market-indices", path: "/trading/markets/indices", label: "지수" },
  { id: "market-investors", path: "/trading/markets/investor-aggregates", label: "투자자 집계" },
  { id: "market-watchlist", path: "/trading/markets/watchlist", label: "구독 설정" },
  { id: "system-status", path: "/trading/system/status", label: "시스템 현황" },
  { id: "portfolio", path: "/trading/portfolio", label: "보유종목·수익률" },
  { id: "settings", path: "/trading/settings", label: "수수료·세금 설정" },
  { id: "builder", path: "/trading/builder", label: "전략 가져오기" },
  { id: "agents", path: "/trading/markets/agents", label: "AI 분석" },
  { id: "watch-dry", path: "/trading/watch-bot", label: "워치봇 모의" },
  { id: "watch-live", path: "/watch-live/watch-bot", label: "워치봇 실전" },
] as const;

async function expectRailOutsideContent(page: Page, isMobile: boolean) {
  const rail = page.getByTestId("global-nav-rail");
  const content = page.getByTestId("global-nav-content");
  const railBox = await rail.boundingBox();
  const contentBox = await content.boundingBox();
  expect(railBox).not.toBeNull();
  expect(contentBox).not.toBeNull();
  if (!railBox || !contentBox) return;

  if (isMobile) {
    expect(railBox.y + railBox.height).toBeLessThanOrEqual(contentBox.y + 1);
  } else {
    expect(railBox.x + railBox.width).toBeLessThanOrEqual(contentBox.x + 1);
  }
  await expect.poll(() => page.evaluate(() =>
    Math.max(
      document.documentElement.scrollWidth - document.documentElement.clientWidth,
      document.body.scrollWidth - document.body.clientWidth,
    ),
  )).toBeLessThanOrEqual(1);
}

test.describe("Track F 전역 네비 레일", () => {
  test.beforeEach(async ({ page }) => {
    const emptyPage = { schema_version: 2, as_of: "", next_refresh_at: "", stale: true, holdings: [], valuations: [], twr: [], period_returns_pct: { one_day: null, one_month: null, ytd: null, all: null }, broker_errors: [] };
    await page.route("**/api/portfolio/public-performance", (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ schema_version: 2, as_of_date: "", status: "unavailable", curve: [], period_returns_pct: { one_day: null, one_month: null, ytd: null, all: null } }) }));
    for (const endpoint of ["snapshots", "overview", "performance"]) {
      await page.route(`**/api/portfolio/${endpoint}`, (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", data: emptyPage, warnings: [] }) }));
    }
    await page.route("**/api/portfolio/projection", (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", data: { calculated_at: "2026-09-05T00:00:00Z", projection_as_of: null, pricing_revision: "navigation-fixture", projections: [] }, warnings: [] }) }));
    await page.route("**/api/portfolio/pricing/settings*", (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", data: { schema_version: 1, accounts: [], runtime_policy: { broker_projection_ttl_seconds: 30, quote_stale_seconds: 10, quote_future_skew_seconds: 5, projection_throttle_ms: 1000 }, pricing_revision: "navigation-fixture", writes_locked: false, warnings: [], rows: [] }, warnings: [] }) }));
    await page.route("**/api/markets/realtime/stream?*", (route) => route.abort());
  });

  for (const route of routes) {
    test(`${route.label} desktop/mobile 라우트가 레일과 비겹침 본문을 렌더한다`, async ({ page, isMobile }, testInfo) => {
      await page.goto(`${gateway}${route.path}`, { waitUntil: "domcontentloaded" });
      const rail = page.getByTestId("global-nav-rail");
      await expect(rail).toBeVisible();
      await expect(page.getByTestId("global-nav-content")).toBeVisible();
      await expect(rail.locator(`[data-nav-id="${route.id}"]`)).toHaveAttribute(
        "aria-current",
        "page",
      );
      if (isMobile) {
        await expect(rail.locator(`[data-nav-id="${route.id}"]`)).toBeInViewport();
      }
      await expectRailOutsideContent(page, Boolean(isMobile));

      mkdirSync(screenshotRoot, { recursive: true });
      await page.screenshot({
        path: path.join(screenshotRoot, `${testInfo.project.name}-${route.id}.png`),
        fullPage: false,
      });
    });
  }

  test("데스크에서 구독 설정과 실전 워치봇에 각각 한 번의 클릭으로 진입한다", async ({ page }) => {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await page.getByTestId("global-nav-rail").getByRole("link", { name: "구독 설정", exact: true }).click();
    await expect(page).toHaveURL(`${gateway}/trading/markets/watchlist`);

    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await page.getByTestId("global-nav-rail").getByRole("link", { name: "워치봇 실전", exact: true }).click();
    await expect(page).toHaveURL(`${gateway}/watch-live/watch-bot`);
  });
});
