/** 요구 14(복원): 화면이 숨겨지면 데스크의 실시간 조회(폴링)가 멈추고, 다시 보이면 재개한다.
 * 원문: 85191759^ ui_components_contracts.py test_desk_live_visibility_guard_pauses_polls_and_reconnects_every_stream
 * (소스 정규식)을 실제 요청 수 단언으로 바꾼 것. 모의 응답만 쓰는 같은-origin 격리 서버. */
import { test, expect } from "../support/n13-offline";

const base = process.env.WEB_GATEWAY_URL!;
test.use({ serviceWorkers: "block", video: "off", trace: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

test("hidden desk stops polling realtime reads and visible desk resumes them", async ({ page, isMobile }) => {
  test.setTimeout(120_000);
  await page.clock.install({ time: new Date("2026-11-04T01:00:00Z") });
  const start = Date.parse("2026-11-04T00:00:00Z") / 1000, end = start + 600;
  let reads = 0;
  const paths: string[] = [];
  await page.route("**/auth/status", r => r.fulfill({ json: { configured: true, authenticated: true } }));
  await page.route("**/api/markets/watchlists/domestic", r => r.fulfill({ json: { data: { configured: true, entries: [{ code: "005930", name: "삼성전자", exchange: "kospi", symbol_verified: true }] } } }));
  await page.route("**/api/markets/realtime/minute-candles/cancel", r => r.fulfill({ json: { state: "cancelled", gate_closed: true, core_ack: true } }));
  await page.route("**/api/markets/realtime/**", r => {
    // 장 상태·VI 알림 폴링은 이 요구(데스크 라이브 데이터 훅의 가시성 보호) 밖의 별도 전역 조회라 세지 않는다(보고서 관찰 사항).
    if (r.request().method() === "GET" && !/\/(cancel|market-status|vi)(\?|$)/.test(r.request().url())) { reads += 1; paths.push(new URL(r.request().url()).pathname); }
    return r.fallback();
  });
  await page.route("**/api/markets/realtime/minute-candles/*", r => {
    if (new URL(r.request().url()).searchParams.get("window") === "today") return r.fallback();
    const rows = [0, 1, 2].map(i => ({ ts: start + i * 60, o: 70000 + i, h: 70000 + i, l: 70000 + i, c: 70000 + i, v: i + 1, finality: "final" }));
    return r.fulfill({ json: { source: "history-cache:KIS", venue: "unified", period: "1m", error: "", current_bar_state: "not_expected", candles: rows,
      minute_display: { api_authority_before: end, minutes: rows.map(c => ({ candle: { ts: c.ts, open: c.o, high: c.h, low: c.l, close: c.c, volume: c.v }, session: "UN:regular", trading_date: "2026-11-04", finality: "final" })),
        sessions: [{ session: "UN:regular", trading_date: "2026-11-04", window_start: start, window_end: end, first_trade_ts: start, api_authority_before: end,
          complete: true, pagination_complete: true, session_start_reached: true, supply_policy_clear: true, parsing_ok: true }] } } });
  });
  await page.goto(base + "/trading/markets");
  await page.locator('[data-desk-symbol="005930"]').click();
  if (isMobile) await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect.poll(async () => Number(await page.locator('[data-desk-chart-code="005930"][data-desk-chart-timeframe="1m"]').getAttribute("data-desk-chart-count"))).toBeGreaterThan(0);
  const setVisibility = (state: "hidden" | "visible") => page.evaluate(s => {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => s });
    Object.defineProperty(document, "hidden", { configurable: true, get: () => s === "hidden" });
    document.dispatchEvent(new Event("visibilitychange"));
  }, state);
  // 대조: 보이는 동안에는 시간이 흐르면 실시간 조회가 계속 나간다.
  const before = reads;
  await page.clock.runFor(120_000);
  await page.waitForTimeout(300);
  expect(reads, "visible desk must keep polling").toBeGreaterThan(before);
  // 숨김: 시간이 흘러도 새 조회가 없다.
  await setVisibility("hidden");
  await page.waitForTimeout(300);
  const hiddenStart = reads; const hiddenPathsFrom = paths.length;
  await page.clock.runFor(120_000);
  await page.waitForTimeout(300);
  const hiddenPaths = paths.slice(hiddenPathsFrom).reduce<Record<string, number>>((acc, p) => ({ ...acc, [p]: (acc[p] ?? 0) + 1 }), {});
  expect(reads, `hidden desk must not poll: ${JSON.stringify(hiddenPaths)}`).toBe(hiddenStart);
  // 복귀: 다시 보이면 조회가 재개된다.
  await setVisibility("visible");
  await page.clock.runFor(120_000);
  await page.waitForTimeout(300);
  expect(reads, "desk must resume polling when visible").toBeGreaterThan(hiddenStart);
});
