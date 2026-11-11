import { installAuctionFixture, measureAuctionBook } from "../support/n13-auction";
import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";

test.describe("정식 국장·미장 데스크", () => {
  test.beforeEach(async ({ isMobile }) => {
    test.skip(Boolean(isMobile), "데스크톱 계약은 모바일 프로젝트에서 건너뛴다.");
  });

  test("국장 데스크가 세션·실데이터 상태·운영 설정을 한 화면에 노출한다", async ({
    page,
  }) => {
    await page.goto(`${gateway}/trading/markets`, {
      waitUntil: "domcontentloaded",
    });
    await expect(page.getByTestId("market-desk")).toBeVisible();
    for (const session of ["정규장", "NXT", "통합"]) {
      await expect(
        page.getByRole("button", { name: session, exact: true }),
      ).toBeVisible();
    }
    await expect(page.getByRole("button", { name: /최근 조회 · .* KST/ })).toBeVisible();

    await page.getByRole("button", { name: "설정", exact: true }).click();
    const settings = page.getByRole("dialog", { name: "데스크 설정" });
    await expect(settings).toBeVisible();
    await expect(settings.getByText("연결 계좌 — 주문/계좌 브로커")).toBeVisible();
    await expect(settings.getByText("종목 목록", { exact: true })).toBeVisible();
    await expect(settings.getByText("시세 인증", { exact: true })).toBeVisible();
    await expect(settings.getByText(/키움증권은.*실계좌/)).toBeVisible();
    await settings.getByRole("button", { name: "설정 닫기" }).last().click();
    await expect(settings).toBeHidden();
  });

  test("미장 데스크는 서버 세션 권위와 미국식 방향색 스코프를 유지한다", async ({
    page,
  }) => {
    await page.goto(`${gateway}/trading/markets/overseas-stock`, {
      waitUntil: "domcontentloaded",
    });
    const desk = page.getByTestId("market-desk");
    await expect(desk).toBeVisible();
    await expect(desk).toHaveAttribute("data-market", "us");
    await expect(desk.locator("[data-desk-us-authority-state]")).toBeVisible();
    await expect(desk.locator("[data-desk-us-authority-state]")).toContainText(
      /^(현재 세션 확인 불가|현재 .+|장 마감|현재 세션 미확인)$/,
    );
    await expect(page.getByRole("link", { name: "국장으로" })).toHaveAttribute(
      "href",
      "/trading/markets",
    );
  });

  test("분봉 첫 요청은 canonical 표시 창과 지표 워밍업 1,680봉을 요청한다", async ({ page }) => {
    const minuteRequests: string[] = [];
    page.on("request", (request) => {
      if (
        request.url().includes("/api/markets/realtime/minute-candles/") &&
        new URL(request.url()).searchParams.get("period") === "1m"
      ) {
        minuteRequests.push(request.url());
      }
    });
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await expect(page.locator("[data-desk-selected-code]")).not.toHaveAttribute(
      "data-desk-selected-code",
      "",
    );
    const requestPromise = page.waitForRequest((request) =>
      request.url().includes("/api/markets/realtime/minute-candles/") &&
      new URL(request.url()).searchParams.get("period") === "1m",
    );
    await page.locator('[data-desk-timeframe-option="1m"]').click();
    const request = await requestPromise;
    expect(new URL(request.url()).searchParams.get("limit")).toBe("1680");
    await page.waitForTimeout(300);
    const beforeResize = minuteRequests.length;
    await page.setViewportSize({ width: 899, height: 900 });
    await page.waitForTimeout(500);
    await page.setViewportSize({ width: 1440, height: 1100 });
    await page.waitForTimeout(700);
    expect(minuteRequests).toHaveLength(beforeResize);
  });
});

test("U10 실제 시가·종가 문구에서 U4 저장 높이·20행·scroll delta", async ({ page, isMobile }, testInfo) => {
  test.skip(Boolean(isMobile), "desktop geometry");
  for (const height of [200, 420, 600]) {
    for (const phase of ["opening_auction", "closing_auction"] as const) {
      await page.setViewportSize({ width: 1180, height: 1000 });
      await page.addInitScript((value) => localStorage.setItem("ds-rsz:ds:kr:rail-orderbook", String(value)), height);
      await installAuctionFixture(page, phase);
      await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
      await expect(page.locator("[data-auction-note]")).toHaveText(phase === "opening_auction" ? "시가 단일가 접수 중" : "종가 단일가 접수 중");
      const measurement = await measureAuctionBook(page, false);
      expect(measurement.preferred).toBe(height);
      await testInfo.attach(`auction-${phase}-${height}`, { body: JSON.stringify(measurement), contentType: "application/json" });
    }
  }
});

test("U10 zero ladder는 0 가격을 그리지 않고 미수신 예상값은 —", async ({ page, isMobile }) => {
  test.skip(Boolean(isMobile), "desktop render");
  await installAuctionFixture(page, "opening_auction", false);
  await page.route("**/api/markets/realtime/orderbook?*", (route) => route.fulfill({
    status: 200, contentType: "application/json", body: JSON.stringify({ orderbooks: [{
      stock_code: "005930", present: true, market: "UN", recv_ts: Date.now(),
      ask_prices: [72400, 72500, 72600, 0, 0, 0, 0, 0, 0, 0], ask_volumes: [0, 2, 3, 0, 0, 0, 0, 0, 0, 0],
      bid_prices: [72300, 72200, 72100, 0, 0, 0, 0, 0, 0, 0], bid_volumes: [0, 2, 3, 0, 0, 0, 0, 0, 0, 0],
      total_ask_volume: 5, total_bid_volume: 5,
    }] }),
  }));
  await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
  await expect(page.locator(".ds-ob-price")).toHaveCount(6);
  await expect(page.locator("[data-auction-note]")).toHaveText("시가 단일가 접수 중");
  await expect(page.getByText("예상체결가", { exact: true }).locator("..")).toContainText("—");
  await expect(page.getByText("예상체결량", { exact: true }).locator("..")).toContainText("—");
});
