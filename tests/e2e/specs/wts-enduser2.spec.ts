/** ENDUSER2: actual local desk; every API/WS is fixture-owned or denied. */
import { test, expect } from "../support/n13-offline";
import { brokerCapabilities } from "../support/broker-capabilities.generated";
import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";

const base = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const artifacts = process.env.N13_ARTIFACT_DIR ?? "/tmp/wts-enduser2-artifacts";
const stamp = "2026-11-04T22:59:00Z";
const start = Date.parse("2026-11-05T00:00:00Z") / 1000;
test.use({ serviceWorkers: "block", colorScheme: "light" });

for (const market of ["kr", "us"] as const) for (const failure of [false, true]) {
  test(`${market} today ${failure ? "failure" : "empty success"}`, async ({ page, isMobile }, testInfo) => {
    test.setTimeout(90_000);
    const errors: string[] = [], mutations: string[] = [];
    let todayReads = 0;
    page.on("pageerror", error => errors.push(error.message));
    await page.addInitScript(() => { localStorage.setItem("ds-theme", "light"); localStorage.setItem("execution-broker-provider", "ls"); localStorage.setItem("execution-account-profile", "prod"); });
    await page.route("**/auth/status", route => new URL(route.request().url()).pathname === "/auth/status"
      ? route.fulfill({ json: { configured: true, authenticated: true, time_anchor: { anchor_id: "a".repeat(32), server_ms: Date.now() } } }) : route.fallback());
    await page.route("**/api/**", async route => {
      const request = route.request(), u = new URL(request.url()), p = u.pathname;
      if (request.method() !== "GET") {
        mutations.push(`${request.method()} ${p}`);
        return route.fulfill({ status: 451, json: { error: "blocked before network" } });
      }
      if (p.endsWith("/order/capability")) return route.fulfill({ json: {
        broker: "ls", profile: "prod", stock_code: market === "kr" ? "005930" : "AAPL", action: "BUY",
        routing_mode: "explicit_exchange", allowed_venues: [], default_venue: "", nxt_membership: "Unknown",
        market_trading_date: "20261105", confirmation_scope_id: "fixture", basis: "confirmed", calendar_state: "KnownOpen", capability_revision: "fixture",
        broker_capabilities: brokerCapabilities("ls"), block_reason: "주문 차단: session_unavailable",
      } });
      if (p.endsWith("/execution/live-orders")) return route.fulfill({ json: { enabled: true } });
      if (p.endsWith("/execution/providers")) return route.fulfill({ json: { providers: [{ provider: "ls", label: "LS증권", profiles: ["prod"] }], default_provider: "ls", default_profile: "prod" } });
      if (p.endsWith("/overseas-stock/capabilities")) return route.fulfill({ json: { overseas: true, reservation: false, policy: { enabled: true } } });
      const minute = p.includes("/minute-candles/") || p.includes("/overseas/candles/") && /m$/.test(u.searchParams.get("period") ?? "");
      if (minute) {
        todayReads++;
        if (failure) return route.fulfill({ status: 502, json: { message: "synthetic upstream failure" } });
        return route.fulfill({ json: market === "kr" ? {
          source: "wts-calendar", venue: "unified", period: "3m", candles: [], error: "",
          trading_date: "2026-11-05", as_of: stamp, state_as_of: stamp,
          window: { start_ts: start - 3600, end_ts: start + 11 * 3600 },
          execution_windows: [{ venue: "nxt", window_ref: "premarket", start_ts: start - 3600, end_ts: start, emission: "Continuous" }],
          window_status: "before_open", coverage_status: "unavailable", empty_kind: "window", empty_reason: "선택 거래 창 시작 전", current_bar_state: "not_expected", current_bar_ts: null,
        } : {
          symbol: "AAPL", exchange: "NAS", period: "1m", source: "history-cache:LS", candles: [], error: "",
          bar_labeling: "interval_start", live_leg_outcome: "no_row", live_leg_rows: 0, live_error: "",
          trading_date: "2026-11-04", as_of: stamp, window_status: "no_data", empty_kind: "window", empty_reason: "no_data", current_bar_state: "not_expected",
        } });
      }
      // Hold the independent chart read: opening today's tab must not wait for
      // the chart's display acknowledgement or its twenty-second timeout.
      if (market === "kr" && p.includes("/daily-candles/")) {
        await new Promise<void>(resolve => page.once("close", () => resolve()));
        return;
      }
      return route.fallback();
    });
    await page.goto(`${base}/trading/markets${market === "us" ? "/overseas-stock" : ""}`, { waitUntil: "domcontentloaded" });
    if (isMobile) {
      await page.locator("button[data-desk-symbol]").first().click();
      await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
    } else {
      await expect(page.locator(`[data-desk-selected-code="${market === "kr" ? "005930" : "AAPL"}"]`)).toBeVisible();
    }
    await page.getByRole("button", { name: isMobile ? "3분봉" : "당일 3분봉", exact: true }).click();
    if (failure) await expect(page.getByText(/당일 3분봉 조회 실패/)).toBeVisible();
    else await expect(page.getByText("아직 표시할 거래가 없습니다.", { exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("today.png"), fullPage: true });
    // Desktop renders the shared trade panel in the rail ticket; mobile renders
    // the same panel inside the order-ticket sheet opened from the CTA.
    const ticket = page.locator(isMobile ? '[data-testid="desk-mobile-ticket"]' : "[data-desk-order-ticket]");
    if (!failure && market === "kr") {
      if (isMobile) await page.getByTestId("desk-mobile-cta").getByRole("button", { name: "매수", exact: true }).click();
      await expect(page.getByTestId("desk-submit-reason")).toContainText("현재 거래 시간에는 주문할 수 없습니다.");
      await expect(ticket.getByRole("button", { name: /주문 (전송|점검)/, exact: true })).toBeDisabled();
    }
    const text = await page.locator("body").innerText();
    const exposed = await ticket.evaluateAll(nodes => nodes.flatMap(node => [node.textContent ?? "", ...Array.from(node.querySelectorAll("[title],[aria-label],[aria-description]")).flatMap(el => [el.getAttribute("title"), el.getAttribute("aria-label"), el.getAttribute("aria-description")].filter(Boolean))]).filter(value => /n18_|COREEXP|unknown_internal|upstream/i.test(value!)));
    expect(exposed).toEqual([]); expect(errors).toEqual([]); expect(todayReads).toBeGreaterThan(0);
    mkdirSync(artifacts, { recursive: true });
    writeFileSync(path.join(artifacts, `${market}-${failure ? "failure" : "empty"}-${testInfo.project.name}.json`), JSON.stringify({ todayReads, errors, mutations, exposed, text }, null, 2));
    await page.screenshot({ path: path.join(artifacts, `${market}-${failure ? "failure" : "empty"}-${testInfo.project.name}-light.png`), fullPage: true });
    expect(mutations.filter(value => /order|preview|execute/i.test(value))).toEqual([]);
  });
}
