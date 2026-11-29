import { mkdirSync } from "node:fs";
import path from "node:path";

import { expect, test } from "../support/n13-offline";

test.use({ video: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });
test.beforeEach(async ({ page }) => {
  await page.route("**/api/markets/realtime/minute-candles/cancel", route => route.fulfill({ json: { cancelled: true } }));
  await page.route("**/api/execution/live-orders", route => route.fulfill({ json: { enabled: false } }));
});

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const artifactDir = process.env.N13_ARTIFACT_DIR ?? "/tmp/n13-step1-artifacts";

test("N14 B 공식 종가 콜드 부트스트랩과 SSE 재연결", async ({ page, isMobile }, testInfo) => {
  await page.clock.install({ time: new Date("2026-09-21T01:00:05Z") });
  await page.addInitScript(() => {
    type MockSource = {
      url: string;
      readyState: number;
      onopen: ((event: Event) => void) | null;
      onmessage: ((event: MessageEvent) => void) | null;
      onerror: ((event: Event) => void) | null;
      close: () => void;
    };
    const sources: MockSource[] = [];
    class MockEventSource {
      static readonly CONNECTING = 0;
      static readonly OPEN = 1;
      static readonly CLOSED = 2;
      readonly url: string;
      readonly withCredentials = false;
      readyState = MockEventSource.CONNECTING;
      onopen: ((event: Event) => void) | null = null;
      onmessage: ((event: MessageEvent) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      constructor(url: string | URL) {
        this.url = String(url);
        sources.push(this);
        window.setTimeout(() => {
          if (this.readyState === MockEventSource.CLOSED) return;
          this.readyState = MockEventSource.OPEN;
          this.onopen?.(new Event("open"));
        }, 0);
      }
      addEventListener() {}
      removeEventListener() {}
      dispatchEvent() { return true; }
      close() { this.readyState = MockEventSource.CLOSED; }
    }
    Object.defineProperty(window, "EventSource", { value: MockEventSource, configurable: true });
    Object.assign(window, {
      __n14QuoteSourceCount: () => sources.filter((source) => source.url.includes("/realtime/stream?")).length,
      __n14EmitQuote: (payload: unknown) => {
        const source = sources.filter((item) => item.url.includes("/realtime/stream?")).at(-1);
        if (!source || source.readyState !== MockEventSource.OPEN) return false;
        source.onmessage?.(new MessageEvent("message", { data: JSON.stringify(payload) }));
        return true;
      },
      __n14DisconnectQuote: () => {
        const source = sources.filter((item) => item.url.includes("/realtime/stream?")).at(-1);
        if (!source) return false;
        source.readyState = MockEventSource.CLOSED;
        source.onerror?.(new Event("error"));
        return true;
      },
    });
  });

  let storedRequests = 0;
  let bootstrapRequests = 0;
  await page.route("**/api/markets/realtime/prices?**", async (route) => {
    const url = new URL(route.request().url());
    if (url.searchParams.get("include_stale") !== "true") return route.fallback();
    if (url.searchParams.get("stored_only") === "true") storedRequests += 1;
    else bootstrapRequests += 1;
    expect(url.searchParams.get("market")).toBe("kr");
    expect(url.searchParams.get("venue")).toBe("unified");
    const codes = (url.searchParams.get("codes") ?? "").split(",").filter(Boolean);
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        source: "ls-last-known",
        market: "kr",
        quote_axis: "unified",
        quotes: codes.map((symbol) => ({
          kind: "snapshot",
          market: "kr",
          symbol,
          quote_axis: "unified",
          price: 71_300,
          source: "daily_close",
          price_date: "2026-09-18",
          quoted_at: null,
          observed_at: "2026-09-20T01:00:00Z",
          stale_reason: "official_daily_close",
          durable_at: null,
        })),
      }),
    });
  });

  await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
  await expect.poll(() => bootstrapRequests).toBeGreaterThan(0);
  expect(storedRequests).toBeGreaterThan(0);
  if (isMobile) {
    await page.locator('[data-desk-symbol="005930"]').click();
  }
  await expect(page.locator("[data-desk-current-price]")).toContainText("71,300");
  await expect(page.locator("[data-desk-price-source]")).toHaveText("일봉 종가 · 2026-09-18");

  await expect.poll(() => page.evaluate(() => (
    window as unknown as { __n14QuoteSourceCount: () => number }
  ).__n14QuoteSourceCount())).toBeGreaterThan(0);
  const emitted = await page.evaluate(() => (
    window as unknown as { __n14EmitQuote: (payload: unknown) => boolean }
  ).__n14EmitQuote({
    code: "005930",
    feed_mode: "unified",
    price: 72_000,
    change: 900,
    change_pct: 1.27,
    trade_volume: 2,
    acc_volume: 10,
    open: 71_500,
    high: 72_100,
    low: 71_400,
    strength: 101,
    date: "20260921",
    trade_time: "100000",
    tz: "Asia/Seoul",
    recv_ts: Date.parse("2026-09-21T01:00:04Z"),
    present: true,
  }));
  expect(emitted).toBe(true);
  const followupEmitted = await page.evaluate(() => (
    window as unknown as { __n14EmitQuote: (payload: unknown) => boolean }
  ).__n14EmitQuote({
    code: "005930",
    feed_mode: "unified",
    price: 72_100,
    change: 1_000,
    change_pct: 1.41,
    trade_volume: 3,
    acc_volume: 13,
    open: 71_500,
    high: 72_100,
    low: 71_400,
    strength: 102,
    date: "20260921",
    trade_time: "100000",
    tz: "Asia/Seoul",
    recv_ts: Date.parse("2026-09-21T01:00:04.050Z"),
    present: true,
  }));
  expect(followupEmitted).toBe(true);
  await expect(page.locator("[data-desk-current-price]")).toContainText("72,100");
  await expect(page.locator("[data-desk-price-source]")).toHaveText("마지막 체결 · 2026. 09. 21. 10:00:00 KST");
  // 요구 8·32(복원): 가격 출처 문구가 실제 체결 시각을 밝히더라도 실시간 연결 상태는 따로 보인다.
  if (!isMobile) await expect(page.locator(".ds-desk-live-status")).toContainText("실시간 연결됨");
  if (isMobile) {
    await page.getByRole("button", { name: "체결", exact: true }).click();
  }
  const tape = page.locator(".ds-card--flush").filter({
    has: page.locator(".ds-card-head").getByText("체결", { exact: true }),
  });
  await expect(tape.locator("tbody tr")).toHaveCount(2);
  await expect(tape.locator("tbody tr").nth(0)).toContainText("72,100");
  await expect(tape.locator("tbody tr").nth(1)).toContainText("72,000");

  const beforeReconnect = bootstrapRequests;
  const disconnected = await page.evaluate(() => (
    window as unknown as { __n14DisconnectQuote: () => boolean }
  ).__n14DisconnectQuote());
  expect(disconnected).toBe(true);
  await expect.poll(() => bootstrapRequests).toBeGreaterThan(beforeReconnect);
  await expect.poll(() => page.evaluate(() => (
    window as unknown as { __n14QuoteSourceCount: () => number }
  ).__n14QuoteSourceCount())).toBeGreaterThan(1);
  const reemitted = await page.evaluate(() => (
    window as unknown as { __n14EmitQuote: (payload: unknown) => boolean }
  ).__n14EmitQuote({
    code: "005930",
    feed_mode: "unified",
    price: 72_000,
    change: 900,
    change_pct: 1.27,
    trade_volume: 2,
    acc_volume: 10,
    open: 71_500,
    high: 72_100,
    low: 71_400,
    strength: 101,
    date: "20260921",
    trade_time: "100001",
    tz: "Asia/Seoul",
    recv_ts: Date.parse("2026-09-21T01:00:04Z"),
    present: true,
  }));
  expect(reemitted).toBe(true);
  await expect(page.locator("[data-desk-current-price]")).toContainText("72,000");
  await expect(page.locator("[data-desk-price-source]")).toHaveText("마지막 체결 · 2026. 09. 21. 10:00:01 KST");

  const screenshotDir = path.join(artifactDir, "screenshots", testInfo.project.name);
  mkdirSync(screenshotDir, { recursive: true });
  await page.screenshot({
    path: path.join(screenshotDir, "n14-b-kr-sse.png"),
    fullPage: true,
  });
});

test("N14 B 미장 휴장 권위도 정규장 종가를 한 번 bootstrap", async ({ page, isMobile }, testInfo) => {
  await page.addInitScript(() => {
    class MockEventSource {
      static readonly CONNECTING = 0;
      static readonly OPEN = 1;
      static readonly CLOSED = 2;
      readonly url: string;
      readonly withCredentials = false;
      readyState = MockEventSource.CONNECTING;
      onopen: ((event: Event) => void) | null = null;
      onmessage: ((event: MessageEvent) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      constructor(url: string | URL) {
        this.url = String(url);
        window.setTimeout(() => {
          if (this.readyState === MockEventSource.CLOSED) return;
          this.readyState = MockEventSource.OPEN;
          this.onopen?.(new Event("open"));
        }, 0);
      }
      addEventListener() {}
      removeEventListener() {}
      dispatchEvent() { return true; }
      close() { this.readyState = MockEventSource.CLOSED; }
    }
    Object.defineProperty(window, "EventSource", { value: MockEventSource, configurable: true });
  });
  const now = Math.floor(Date.now() / 1_000);
  const generation = "a".repeat(64);
  await page.route("**/api/markets/overseas/session-authority?**", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        schema_version: 1,
        market: "us",
        exchange: "NAS",
        state: "closed",
        reason: "calendar_closed",
        as_of: now,
        valid_until: now + 25,
        active_session: null,
        trading_date: "2026-09-20",
        session_start_ts: null,
        calendar_state: "confirmed_closed",
        basis: "confirmed",
        slot_generation: generation,
        calendar_generation: generation,
        authority_generation: generation,
      }),
    });
  });

  let storedRequests = 0;
  let bootstrapRequests = 0;
  await page.route("**/api/markets/realtime/prices?**", async (route) => {
    const url = new URL(route.request().url());
    if (url.searchParams.get("include_stale") !== "true") return route.fallback();
    if (url.searchParams.get("stored_only") === "true") storedRequests += 1;
    else bootstrapRequests += 1;
    expect(url.searchParams.get("market")).toBe("us");
    expect(url.searchParams.get("session")).toBe("regular");
    const codes = (url.searchParams.get("codes") ?? "").split(",").filter(Boolean);
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        source: "ls-last-known",
        market: "us",
        quote_axis: "regular",
        quotes: codes.map((symbol) => ({
          kind: "snapshot",
          market: "us",
          symbol,
          quote_axis: "regular",
          price: 249.75,
          source: "daily_close",
          price_date: "2026-09-18",
          quoted_at: null,
          observed_at: "2026-09-20T01:00:00Z",
          stale_reason: "official_daily_close",
          durable_at: null,
        })),
      }),
    });
  });

  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  await expect.poll(() => [storedRequests, bootstrapRequests]).toEqual([1, 1]);
  if (isMobile) await page.locator('[data-desk-symbol="AAPL"]').click();
  await expect(page.locator("[data-desk-us-authority-state]")).toHaveAttribute("data-desk-us-authority-state", "closed");
  await expect(page.locator("[data-desk-current-price]")).toContainText("249.75");
  await expect(page.locator("[data-desk-price-source]")).toHaveText("정규장 종가 · 2026-09-18");

  const screenshotDir = path.join(artifactDir, "screenshots", testInfo.project.name);
  mkdirSync(screenshotDir, { recursive: true });
  await page.screenshot({
    path: path.join(screenshotDir, "n14-b-us-closed.png"),
    fullPage: true,
  });
});
