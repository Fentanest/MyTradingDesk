import { expect, test, type Page } from "../support/authenticated";
import { installIndicesFixture } from "../support/n13-u9-fixture";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";

async function expectNoPageOverflow(page: Page) {
  await expect
    .poll(() =>
      page.evaluate(() => {
        const elements = [
          document.documentElement,
          document.body,
          document.querySelector(".ds-board-content"),
        ].filter((element): element is HTMLElement => element instanceof HTMLElement);
        return Math.max(...elements.map((element) => element.scrollWidth - element.clientWidth));
      }),
    )
    .toBeLessThanOrEqual(1);
}

test.describe("정식 보드 모바일 재설계", () => {
  test.beforeEach(async ({ isMobile }) => {
    test.skip(!isMobile, "모바일 보드 계약은 모바일 프로젝트에서만 검증한다.");
  });

  test("workspace만 basePath 상대 manifest와 설치 아이콘을 노출한다", async ({ page }) => {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    const manifestLink = page.locator('link[rel="manifest"]');
    await expect(manifestLink).toHaveAttribute("href", "/trading/manifest.webmanifest");
    await expect(page.locator('link[rel="apple-touch-icon"]')).toHaveAttribute(
      "href",
      "/trading/apple-touch-icon.png",
    );

    const manifestResponse = await page.request.get(`${gateway}/trading/manifest.webmanifest`);
    expect(manifestResponse.status()).toBe(200);
    const manifest = await manifestResponse.json();
    expect(manifest.start_url).toBe("./markets");
    expect(manifest.display).toBe("standalone");
    expect(manifest.short_name).toBe("MTD");
    expect(manifest.icons).toHaveLength(2);
    expect(await page.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).length)).toBe(0);

    await page.goto(`${gateway}/watch-live/watch-bot`, { waitUntil: "domcontentloaded" });
    await expect(page.locator('link[rel="manifest"]')).toHaveCount(0);
    await expect(page.locator('link[rel="apple-touch-icon"]')).toHaveCount(0);
  });

  test("지수 워크벤치는 도구를 접고 확대 중 내비와 배경 스크롤을 잠근다", async ({ page }) => {
    await installIndicesFixture(page);
    await page.goto(`${gateway}/trading/markets/indices`, { waitUntil: "domcontentloaded" });
    await expect(page.locator(".ds-topbar-title")).toHaveText("시장 지수");
    await expect(page.locator(".ds-indices-workbench-grid.has-panel")).toHaveCSS("grid-template-columns", /.+/);
    const chartBox = await page.locator(".ds-indices-chart").boundingBox();
    expect(chartBox?.height).toBe(360);
    const chartBoxView = await page.locator(".ds-indices-chart").boundingBox();
    const panelBox = await page.locator(".ds-indices-side-panel").boundingBox();
    expect(panelBox && chartBoxView && panelBox.y >= chartBoxView.y + chartBoxView.height - 1).toBeTruthy();

    const secondaryTools = page.locator("#indices-secondary-tools");
    await expect(secondaryTools).toBeHidden();
    await page.getByRole("button", { name: "도구", exact: true }).click();
    await expect(secondaryTools).toBeVisible();

    await page.getByRole("button", { name: "확대", exact: true }).click();
    const expanded = page.locator(".ds-indices-chart-shell.is-expanded");
    await expect(expanded).toHaveCSS("position", "fixed");
    await expect(expanded).toHaveCSS("z-index", "140");
    await expect(page.locator("body")).toHaveCSS("overflow", "hidden");
    await expect(page.getByRole("navigation", { name: "전역 주요 화면" })).toBeHidden();

    await page.getByRole("button", { name: "축소", exact: true }).click();
    await expect(page.locator("body")).not.toHaveCSS("overflow", "hidden");
    await expect(page.getByRole("navigation", { name: "전역 주요 화면" })).toBeVisible();
    await expectNoPageOverflow(page);
  });

  for (const board of [
    {
      path: "/trading/markets/investor-aggregates",
      storageKey: "agg-0440",
      cards: "investor-0440-mobile-cards",
    },
    {
      path: "/trading/markets/agents",
      storageKey: "agents-runs",
      cards: "agents-runs-mobile-cards",
    },
  ] as const) {
    test(`${board.path}는 핵심 카드와 비파괴 높이 제한을 쓴다`, async ({ page }) => {
      await page.addInitScript((storageKey) => {
        window.localStorage.setItem(`ds-rsz:${storageKey}`, "1200");
      }, board.storageKey);
      await page.goto(`${gateway}${board.path}`, { waitUntil: "domcontentloaded" });

      const cards = page.getByTestId(board.cards);
      await expect(cards).toBeVisible();
      const resizable = cards.locator("xpath=ancestor::*[contains(@class, 'ds-rsz')][1]");
      const box = await resizable.boundingBox();
      expect(box?.height).toBeLessThanOrEqual(0.6 * 839 + 1);
      await expect
        .poll(() => page.evaluate((storageKey) => window.localStorage.getItem(`ds-rsz:${storageKey}`), board.storageKey))
        .toBe("1200");

      const firstCard = cards.locator(".ds-mobile-data-card").first();
      if (await firstCard.count()) {
        await firstCard.locator("summary").click();
        await expect(firstCard).toHaveAttribute("open", "");
      }
      await expectNoPageOverflow(page);
    });
  }

  test("전역 registry 레일은 12개 화면을 보이고 링크 이동에 시트 히스토리를 만들지 않는다", async ({ page }) => {
    await page.goto(`${gateway}/trading/markets/indices`, {
      waitUntil: "domcontentloaded",
    });
    const nav = page.getByRole("navigation", { name: "전역 주요 화면" });
    await expect(nav.locator("[data-nav-id]")).toHaveCount(13);
    await nav.getByRole("link", { name: "국내 주식 데스크", exact: true }).click();
    await expect(page).toHaveURL(`${gateway}/trading/markets`);
    await page.goBack();
    await expect(page).toHaveURL(`${gateway}/trading/markets/indices`);
    await expect
      .poll(() =>
        page.evaluate(
          () => history.state?.__mytradingdeskSheet as string | undefined,
        ),
      )
      .toBeUndefined();
  });

  for (const [path, title] of [
    ["/trading/builder", "전략 가져오기"],
    ["/trading/watch-bot", "워치봇 모의"],
    ["/trading/markets/agents", "AI 분석"],
    ["/trading/markets/watchlist", "구독 설정"],
    ["/trading/markets/investor-aggregates", "투자자 매매동향"],
  ] as const) {
    test(`${title} 보드가 registry 레일과 독립 스크롤을 유지한다`, async ({ page }) => {
      await page.goto(`${gateway}${path}`, { waitUntil: "domcontentloaded" });
      await expect(page.locator(".ds-topbar-title")).toHaveText(title);
      await expect(page.getByRole("navigation", { name: "전역 주요 화면" })).toBeVisible();
      await expect(page.locator(".ds-board-shell > .ds-sidebar")).toHaveCount(0);
      await expect(page.locator(".ds-mobile-nav")).toHaveCount(0);
      await expectNoPageOverflow(page);
    });
  }
});
