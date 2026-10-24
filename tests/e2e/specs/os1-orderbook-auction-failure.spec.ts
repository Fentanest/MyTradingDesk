import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:13211";
type Failure = "network" | "503" | "present_false";

const bookResponse = () => ({ market: "kr", quote_axis: "unified", orderbooks: [{
  quote_axis: "unified", price_date: "2026-09-25", quoted_at: "2026-09-25T00:00:00Z", source: "feed_snapshot", kind: "snapshot", display_only: true, query_failed: false,
  stock_code: "005930", present: true, market: "UN", recv_ts: Date.now(),
  ask_prices: [72500], ask_volumes: [5], bid_prices: [72400], bid_volumes: [4],
  total_ask_volume: 5, total_bid_volume: 4,
}] });

async function installAuction(page: import("@playwright/test").Page, enabled: boolean) {
  await page.route("**/api/markets/realtime/auction-indication?*", (route) => route.fulfill({
    status: 200, contentType: "application/json",
    body: JSON.stringify({ schema_version: 1, capabilities: enabled ? ["auction_indication_v1"] : [],
      items: enabled ? [{ schema_version: 1, symbol: "005930", venue: "unified", state: "available",
        phase: "opening_auction", activation_id: "os1:1", source_time: "2026-09-25T08:50:00+09:00",
        recv_ts: 1790293800000, expected_price: "72400", expected_volume: "0" }] : [] }),
  }));
}

async function installFreshSse(page: import("@playwright/test").Page) {
  await page.addInitScript(() => {
    class BookEventSource {
      static CLOSED = 2;
      readyState = 0;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      private listeners = new Map<string, Array<(event: MessageEvent) => void>>();
      private timer: number | null = null;
      constructor(url: string) {
        if (!url.includes("orderbook-stream")) return;
        const publish = () => {
          this.readyState = 1;
          this.onopen?.(new Event("open"));
          this.emit("axis", JSON.stringify({ capabilities: ["auction_indication_v1"] }));
          this.emit("auction", JSON.stringify({
            schema_version: 1, symbol: "005930", venue: "unified", state: "available",
            phase: "opening_auction", activation_id: "os1:sse:1", source_time: "2026-09-25T08:50:00+09:00",
            recv_ts: 1790293800000, expected_price: "72400", expected_volume: "0",
          }));
          this.emit("orderbook", JSON.stringify({
            stock_code: "005930", recv_ts: Date.now(),
            ask_prices: [72500], ask_volumes: [5], bid_prices: [72400], bid_volumes: [4],
            total_ask_volume: 5, total_bid_volume: 4,
          }));
        };
        window.setTimeout(publish, 50);
        this.timer = window.setInterval(publish, 500);
      }
      addEventListener(name: string, handler: (event: MessageEvent) => void) {
        this.listeners.set(name, [...(this.listeners.get(name) ?? []), handler]);
      }
      private emit(name: string, data: string) {
        for (const handler of this.listeners.get(name) ?? []) handler(new MessageEvent(name, { data }));
      }
      close() { if (this.timer != null) window.clearInterval(this.timer); this.readyState = 2; }
    }
    Object.defineProperty(window, "EventSource", { configurable: true, value: BookEventSource });
  });
}

async function installQuietSse(page: import("@playwright/test").Page) {
  // 204 fixture의 EventSource 자동 재연결은 auction 값을 잠깐 지운다.
  // REST 실패/잔존 케이스는 프레임 없는 연결로 고정해 같은 상태를 검증한다.
  await page.addInitScript(() => {
    class QuietEventSource {
      static CLOSED = 2;
      readyState = 0;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      addEventListener() {}
      close() { this.readyState = 2; }
    }
    Object.defineProperty(window, "EventSource", { configurable: true, value: QuietEventSource });
  });
}

async function installBookFailure(page: import("@playwright/test").Page, failure: Failure, initialSuccess: boolean) {
  let fail = !initialSuccess;
  await page.route("**/api/markets/realtime/orderbook?*", (route) => {
    if (!fail) return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(bookResponse()) });
    if (failure === "network") return route.abort("failed");
    if (failure === "503") return route.fulfill({ status: 503, body: "fixture unavailable" });
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ orderbooks: [{ stock_code: "005930", present: false }] }) });
  });
  return () => { fail = true; };
}

async function expectAuction(page: import("@playwright/test").Page) {
  await expect(page.getByText("예상체결가", { exact: true }).locator("..")).toContainText("72,400");
  await expect(page.getByText("예상체결량", { exact: true }).locator("..")).toContainText("0");
  await expect(page.locator("[data-auction-note]")).toHaveText("시가 단일가 접수 중");
}

for (const failure of ["network", "503", "present_false"] as const) {
  for (const state of ["fresh_sse", "retained", "absent"] as const) {
    test(`OS-1 on ${failure} × ${state}`, async ({ page, isMobile }) => {
      test.setTimeout(90_000);
      await installAuction(page, true);
      if (state === "fresh_sse") await installFreshSse(page);
      else await installQuietSse(page);
      const fail = await installBookFailure(page, failure, state === "retained");
      await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
      if (isMobile) { await page.locator("button[data-desk-symbol]").first().click(); await page.getByRole("button", { name: "호가", exact: true }).click(); }
      if (state === "retained") {
        await expect(page.locator('[data-desk-orderbook-source="rest-fallback"]')).toBeVisible();
        fail();
      }
      await expectAuction(page);
      if (state === "fresh_sse") {
        await expect(page.locator('[data-desk-orderbook-source="stream"]')).toBeVisible();
      } else if (state === "retained") {
        await expect(page.locator('[data-desk-orderbook-source="stale"]')).toHaveText("조회 실패 · 이전 호가");
      } else {
        await expect(page.locator(".ds-card-head").filter({ hasText: /^호가/ }).locator(".ds-badge").first()).toHaveText("조회 실패");
        await expect(page.locator("[data-desk-orderbook-source]")).toHaveCount(0);
        await expect(page.locator(".ds-ob-price")).toHaveCount(0);
      }
    });
  }
  test(`OS-1 off ${failure} retains failure display`, async ({ page, isMobile }) => {
    await installAuction(page, false);
    await installQuietSse(page);
    await installBookFailure(page, failure, false);
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
      if (isMobile) { await page.locator("button[data-desk-symbol]").first().click(); await page.getByRole("button", { name: "호가", exact: true }).click(); }
    await expect(page.locator(".ds-card-head").filter({ hasText: /^호가/ }).locator(".ds-badge").first()).toHaveText("조회 실패");
    await expect(page.locator("[data-desk-orderbook-source]")).toHaveCount(0);
    await expect(page.locator("[data-auction-note]")).toHaveCount(0);
    await expect(page.getByText("예상체결가", { exact: true }).locator("..")).toContainText("―");
  });
}
