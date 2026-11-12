import { writeFileSync } from "node:fs";
import { expect, test } from "../support/n13-offline";

test.use({ video: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";

test("realtime sources 1: US orderbook pushes change prices with zero REST, disconnect labels fallback and recovers", async ({ page }, testInfo) => {
  test.setTimeout(90_000);
  await page.route("**/api/markets/overseas/session-authority?**", route => {
    const now = Math.floor(Date.now() / 1000);
    return route.fulfill({ json: { schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "session_open", as_of: now, valid_until: now + 25, active_session: "regular", trading_date: "2026-11-12", session_start_ts: now - 100, calendar_state: "confirmed_open", basis: "confirmed", slot_generation: "a".repeat(64), calendar_generation: "a".repeat(64), authority_generation: "a".repeat(64) } });
  });
  await page.route("**/api/execution/live-orders", route => route.fulfill({ json: { enabled: false } }));
  await page.route("**/api/markets/realtime/minute-candles/cancel", route => route.fulfill({ json: { cancelled: true } }));
  let polls = 0;
  await page.route("**/api/markets/realtime/orderbook?**", route => {
    polls++;
    return route.fulfill({ json: { market: "us", quote_axis: "regular", orderbooks: [{ stock_code: "AAPL", present: true, quote_axis: "regular", price_date: "2026-11-12", quoted_at: "2026-11-12T15:00:03Z", source: "feed_snapshot", recv_ts: 1794495603000, ask_prices: [254], ask_volumes: [9], bid_prices: [250], bid_volumes: [6] }] } });
  });
  await page.addInitScript(() => {
    type Control = { price: number; down: boolean };
    const control: Control = { price: 251, down: false };
    Object.assign(window, { realtimeBookControl: control });
    class Source {
      static CLOSED = 2;
      readyState = 1;
      onerror: (() => void) | null = null;
      private handlers = new Map<string, (e: MessageEvent) => void>();
      private timer: number | null = null;
      constructor(readonly url: string) {
        if (!url.includes("orderbook-stream") || !url.includes("market=us")) return;
        this.timer = window.setInterval(() => {
          if (control.down) { this.onerror?.(); return; }
          const session = new URL(url, location.href).searchParams.get("session");
          this.handlers.get("orderbook")?.(new MessageEvent("orderbook", { data: JSON.stringify({ stock_code: "AAPL", market: "us-nasdaq", session_code: session, date: "20261112", hotime: "100002", tz: "America/New_York", ask_prices: [control.price], ask_volumes: [7], bid_prices: [250], bid_volumes: [6], total_ask_volume: 7, total_bid_volume: 6 }) }));
        }, 300);
      }
      addEventListener(name: string, fn: (e: MessageEvent) => void) { this.handlers.set(name, fn); }
      close() { if (this.timer != null) clearInterval(this.timer); this.readyState = 2; }
    }
    Object.defineProperty(window, "EventSource", { configurable: true, value: Source });
  });
  const observations: unknown[] = [];
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  await expect(page.locator('[data-desk-orderbook-source="stream"]')).toBeVisible();
  await expect(page.locator(".ds-ob-price").filter({ hasText: "251.00" }).first()).toBeVisible();
  const before = polls;
  await page.evaluate(() => { (window as unknown as { realtimeBookControl: { price: number } }).realtimeBookControl.price = 252; });
  await expect(page.locator(".ds-ob-price").filter({ hasText: "252.00" }).first()).toBeVisible();
  await page.waitForTimeout(5200);
  expect(polls - before).toBe(0);
  observations.push({ at: Date.now(), price: 252, requests: polls - before, label: await page.locator('[data-desk-orderbook-source="stream"]').textContent(), sourceTime: await page.locator(".ds-card-head").filter({ hasText: /^호가/ }).textContent() });
  await page.evaluate(() => { (window as unknown as { realtimeBookControl: { down: boolean } }).realtimeBookControl.down = true; });
  await expect(page.locator('[data-desk-orderbook-source="rest-fallback"]')).toContainText("보조 조회");
  await expect(page.locator(".ds-ob-price").filter({ hasText: "254.00" }).first()).toBeVisible();
  await expect(page.locator(".ds-card-head").filter({ hasText: /^호가/ })).toContainText("ET");
  observations.push({ at: Date.now(), price: 254, label: await page.locator('[data-desk-orderbook-source="rest-fallback"]').textContent(), sourceTime: await page.locator(".ds-card-head").filter({ hasText: /^호가/ }).textContent() });
  await page.evaluate(() => { Object.assign((window as unknown as { realtimeBookControl: object }).realtimeBookControl, { down: false, price: 253 }); });
  await expect(page.locator('[data-desk-orderbook-source="stream"]')).toBeVisible();
  await expect(page.locator(".ds-ob-price").filter({ hasText: "253.00" }).first()).toBeVisible();
  observations.push({ at: Date.now(), price: 253, label: await page.locator('[data-desk-orderbook-source="stream"]').textContent(), sourceTime: await page.locator(".ds-card-head").filter({ hasText: /^호가/ }).textContent() });
  writeFileSync(testInfo.outputPath("time-price-label.json"), JSON.stringify(observations, null, 2));
  await testInfo.attach("time-price-label", { body: JSON.stringify(observations, null, 2), contentType: "application/json" });
  await page.screenshot({ path: testInfo.outputPath("us-orderbook.png") });
});
