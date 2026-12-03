import type { Locator } from "@playwright/test";
import { expect, test } from "../support/n13-offline";
import { gateway } from "../support/require-target";

test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH }, video: "off", serviceWorkers: "block" });

async function expectReadable(label: Locator, container: Locator) {
  await expect(label).toBeVisible();
  const bounds = await container.boundingBox();
  expect(bounds).not.toBeNull();
  await expect.poll(() => label.evaluate((element, box) => {
    if (!box) return false;
    const text = document.createRange();
    text.selectNodeContents(element);
    return element.scrollWidth <= element.clientWidth + 1
      && element.scrollHeight <= element.clientHeight + 1
      && [...text.getClientRects()].every(rect =>
        rect.left >= box.x - 1 && rect.right <= box.x + box.width + 1
        && rect.top >= box.y - 1 && rect.bottom <= box.y + box.height + 1
      );
  }, bounds)).toBe(true);
}

test("W#58 미장 종목명·거래소·세션을 좁은 화면에서 끝까지 표시한다", async ({ page, isMobile }, info) => {
  const symbol = "BRK.B";
  const name = "Berkshire Hathaway Inc. Class B";
  let confirmed = true;
  await page.route("**/api/markets/watchlists/overseas", route => route.fulfill({ json: {
    status: "success",
    data: { market: "overseas", configured: true, count: 1, entries: [{
      symbol, name, exchange: confirmed ? "NYS" : "", orderExchange: confirmed ? "NYSE" : "",
      productTypeCode: "512", realtimeKey: symbol,
    }] },
  } }));
  await page.route("**/api/markets/overseas/session-authority?*", route => {
    if (!confirmed) return route.fulfill({ status: 503, json: { code: "fixture_unavailable" } });
    const now = Math.floor(Date.now() / 1000);
    return route.fulfill({ json: {
      schema_version: 1, market: "us", exchange: "NYS", state: "open", reason: "verified_open",
      as_of: now, valid_until: now + 30, active_session: "premarket", trading_date: "2026-09-04",
      session_start_ts: now - 60, calendar_state: "confirmed_open", basis: "confirmed",
      slot_generation: "c".repeat(64), calendar_generation: "d".repeat(64), authority_generation: "e".repeat(64),
    } });
  });

  for (const widths of isMobile ? [[360, 390, 601, 900], [360]] : [[1280, 901], [901]]) {
    await page.setViewportSize({ width: widths[0], height: 900 });
    await page.goto(`${gateway}/trading/markets/overseas-stock`);
    if (isMobile) await page.locator(`button[data-desk-symbol="${symbol}"]`).click();
    const header = page.locator(isMobile ? ".ds-desk-mobile-symbol-title-row" : ".ds-desk-topbar");
    const title = header.getByText(name, { exact: true });
    const meta = header.locator(`[data-desk-selected-code="${symbol}"]`);
    const session = page.locator("[data-desk-us-authority-state]:visible");
    await expect(meta).toHaveText(confirmed ? "BRK.B · 뉴욕증권거래소 · 프리마켓" : "BRK.B · 거래소 확인 필요");
    await expect(session).toHaveText(confirmed ? "현재 프리마켓" : "현재 세션 확인 불가");
    for (const width of widths) {
      await page.setViewportSize({ width, height: 900 });
      await expect(title).toHaveCSS("white-space", "normal");
      await expect(meta).toHaveCSS("white-space", "normal");
      await expectReadable(title, header);
      await expectReadable(meta, header);
      await expectReadable(session, isMobile ? page.getByTestId("desk-mobile-symbol") : header);
      if (confirmed && [360, 601, 901].includes(width)) {
        await header.screenshot({ path: info.outputPath(`us-header-${width}.png`) });
      }
    }
    confirmed = false;
  }
});
