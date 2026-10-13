import type { Page } from "@playwright/test";
import { expect } from "./n13-offline";

/** API fixtures only: exercise actual U10 rendering, never replace DOM text/rows. */
export async function installAuctionFixture(page: Page, phase: "opening_auction" | "closing_auction", available = true) {
  await page.route("**/api/markets/realtime/auction-indication?*", async (route) => {
    const query = new URL(route.request().url()).searchParams;
    const venue = query.get("market") === "J" ? "krx" : query.get("market") === "NX" ? "nxt" : "unified";
    const row = {
      schema_version: 1, symbol: query.get("codes")?.split(",")[0], venue,
      state: available ? "available" : "pending", reason: null,
      phase, activation_id: "fixture:7:1:1", source_time: "2026-09-25T08:50:00+09:00", recv_ts: 1790293800000,
      expected_price: available ? "72400" : null, expected_volume: available ? "0" : null,
      change_sign: null, change: null, change_rate: null, expected_ask: null, expected_bid: null,
      expected_ask_qty: null, expected_bid_qty: null,
    };
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ schema_version: 1, capabilities: ["auction_indication_v1"], items: [row] }) });
  });
}
export async function measureAuctionBook(page: Page, mobile: boolean) {
  await page.evaluate(() => document.fonts.ready);
  const box = page.locator(mobile ? ".ds-desk-mobile-tab-content" : ".ds-rsz--content-minimum").first();
  await expect(box.locator("[data-auction-note]")).toBeVisible();
  await expect(box.locator(".ds-ob-price")).toHaveCount(20);
  await expect(box.locator(".ds-ob-qty-num")).toHaveCount(20);
  await expect.poll(() => box.locator(mobile ? ":scope" : ".ds-rsz-body").evaluate((node) => node.scrollHeight - node.clientHeight)).toBeLessThanOrEqual(1);
  const measurement = await box.evaluate((node) => {
    const body = node.querySelector<HTMLElement>(".ds-rsz-body") ?? node;
    const bounds = body.getBoundingClientRect();
    return {
      preferred: Number(node.getAttribute("data-desk-preferred-height")),
      applied: Number(node.getAttribute("data-desk-applied-height")),
      bodyDelta: body.scrollHeight - body.clientHeight,
      rows: [...node.querySelectorAll<HTMLElement>(".ds-ob-table tbody tr")].filter((row) => row.querySelector(".ds-ob-price")).map((row) => {
        const rect = row.getBoundingClientRect();
        return { height: rect.height, visible: rect.top >= bounds.top - 1 && rect.bottom <= bounds.bottom + 1 };
      }),
    };
  });
  expect(measurement.rows).toHaveLength(20);
  expect(measurement.rows.every((row) => row.visible)).toBeTruthy();
  expect(measurement.bodyDelta).toBeLessThanOrEqual(1);
  if (mobile) {
    expect(measurement.rows.every((row) => row.height >= 32)).toBeTruthy();
    await expect(box.locator(".ds-rsz-handle")).toHaveCount(0);
  }
  return measurement;
}
