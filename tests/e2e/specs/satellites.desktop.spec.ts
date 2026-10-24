/**
 * 위성 보드 공용 셸 E2E 계약.
 *
 * 결론: 공용 셸은 P5 전역 레일과 화면별 active 항목으로 판정한다. 제거된
 * `MyTradingDesk` 가시 문자열은 셸의 구조·탐색 계약을 보장하지 않아 기각한다.
 */
import { expect, test } from "../support/authenticated";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";

const boards = [
  ["/trading/markets/watchlist", "구독 설정", "market-watchlist"],
  ["/trading/markets/investor-aggregates", "투자자 매매동향", "market-investors"],
] as const;

test.describe("정식 위성 보드", () => {
  test.beforeEach(async ({ isMobile }) => {
    test.skip(Boolean(isMobile), "데스크톱 계약은 모바일 프로젝트에서 건너뛴다.");
  });

  for (const [path, title, navigationId] of boards) {
    test(`${title} 보드가 공용 셸에서 열린다`, async ({ page }) => {
      await page.goto(`${gateway}${path}`, { waitUntil: "domcontentloaded" });
      await expect(page.locator(".ds-topbar-title")).toHaveText(title);
      const rail = page.getByTestId("global-nav-rail");
      await expect(rail).toBeVisible();
      await expect(rail.locator(`[data-nav-id="${navigationId}"]`)).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
  }
});
