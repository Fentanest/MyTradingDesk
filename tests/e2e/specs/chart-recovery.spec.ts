/** Recovery uses the real shared runner, fake time and same-origin synthetic reads only. */
import { test, expect } from "../support/n13-offline";
import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
const base = process.env.WEB_GATEWAY_URL!;
const output = process.env.N13_ARTIFACT_DIR!;
const boundary = Date.parse("2026-09-09T14:10:00Z") / 1000;
test.use({ video: "off", trace: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

for (const market of ["kr", "us"] as const) test(`${market} chart recovers after first/continuation failures with three bounded retries`, async ({ context, isMobile }) => {
  test.skip(isMobile, "desktop chart fixture");
  test.setTimeout(180_000);
  const evidence: unknown[] = [];
  for (const scenario of ["first", "empty-partial", "received-partial", "failed-rows", "exhausted", "hidden"] as const) {
    const page = await context.newPage();
    await page.clock.install({ time: new Date(boundary * 1000) });
    const calls: { at: number; continuation: boolean; validation: string | null; status: number }[] = [];
    let attempts = 0, releaseContinuation: (() => void) | undefined;
    const continuationGate = new Promise<void>(resolve => { releaseContinuation = resolve; });
    const response = (n: number) => {
      const candles = Array.from({ length: n }, (_, i) => ({ ts: boundary - (5 - i) * 60, ts_end: boundary - (4 - i) * 60,
        o: 100 + i, h: 102 + i, l: 99 + i, c: 101 + i, v: 2, finality: "final", session: "regular",
        trading_date: "2026-09-09", local_date: "20260909", local_time: `100${5 + i}00`, local_time_end: `100${6 + i}00` }));
      return { symbol: market === "us" ? "AAPL" : "005930", exchange: "NAS", venue: "unified", period: "1m", session: "all",
        source: "recovery-synthetic", timezone: "America/New_York", session_exact: true, bar_labeling: "interval_start",
        candles, count: n, total_count: n, truncated: false, stale: false, error: "", empty_reason: "", desk_chart: null,
        current_bar_state: "not_expected", current_bar_ts: null, live_leg_outcome: "bars", trading_date: "2026-09-09",
        state_as_of: new Date(boundary * 1000).toISOString(), retry_at: new Date((boundary + 600) * 1000).toISOString(),
        cache: { expires_at: boundary + 600, client_ttl_sec: 30 } };
    };
    await page.route(market === "kr" ? "**/api/markets/realtime/minute-candles/*" : "**/api/markets/overseas/candles/*", async r => {
      const u = new URL(r.request().url());
      if (r.request().method() !== "GET") return r.fallback();
      if (u.searchParams.get("period") !== "1m" || u.searchParams.get("window") === "today") return r.fulfill({ json: { ...response(0), period: "D" } });
      // The auxiliary 60s read cannot satisfy or increment the main chart runner.
      if (!u.searchParams.has("acquisition") && u.searchParams.get("validation") !== "periodic") return r.fulfill({ json: response(5) });
      const continuation = u.searchParams.has("continuation");
      if (!continuation) attempts++;
      const partial = scenario === "empty-partial" || scenario === "received-partial";
      const fails = scenario === "exhausted" ? attempts <= 4 : attempts === 1;
      let body: object = response(5), status = 200;
      if (fails && partial && !continuation) body = { ...response(scenario === "received-partial" ? 2 : 0), empty_kind: "acquisition_partial",
        chart_acquisition: { contract: "minute_first_page_v1", state: "partial", acquisition_id: "recovery", revision: 1, continuation: "a".repeat(64),
          request_generation: Number(u.searchParams.get("request_generation")), api_authority_before: boundary, deadline_ms: boundary * 1000 + 20000,
          provider_calls_total: 1, display_rows: [], complete: false, pagination_complete: false } };
      else if (fails && scenario === "failed-rows") body = { ...response(5), error: "합성 부분 실패", empty_kind: "query_failed",
        chart_acquisition: { contract: "minute_first_page_v1", state: "failed", acquisition_id: "recovery", revision: 1, continuation: null,
          request_generation: Number(u.searchParams.get("request_generation")), api_authority_before: boundary, deadline_ms: boundary * 1000 + 20000,
          provider_calls_total: 1, display_rows: [], complete: false, pagination_complete: false } };
      else if (fails) { status = 502; body = { error: "합성 첫 실패", empty_kind: "query_failed", candles: [] }; }
      calls.push({ at: await page.evaluate(() => Date.now()), continuation, validation: u.searchParams.get("validation"), status });
      if (fails && partial && continuation) await continuationGate;
      return r.fulfill({ status, json: body });
    });
    try {
      await page.goto(base + (market === "kr" ? "/trading/markets" : "/trading/markets/overseas-stock"));
      if (market === "kr") await page.locator('[data-desk-symbol="005930"]').click();
      await page.locator('[data-desk-timeframe-option="1m"]').click();
      await page.clock.pauseAt(await page.evaluate(() => Date.now() + 100));
      const chart = page.locator(`[data-desk-chart-code="${market === "kr" ? "005930" : "AAPL"}"][data-desk-chart-timeframe="1m"]`);
      await expect.poll(() => calls.length).toBeGreaterThan(0);
      if (scenario === "empty-partial" || scenario === "received-partial") {
        await page.clock.runFor(100);
        await expect.poll(() => calls.length).toBe(2);
        await expect(chart).toHaveAttribute("data-desk-chart-count", scenario === "received-partial" ? "2" : "0");
        // Empty previews must never paint an acquisition badge, even before the failed continuation.
        await expect(chart.getByText("불러오는 중 · 부분 자료 기준", { exact: true })).toHaveCount(scenario === "received-partial" ? 1 : 0);
        releaseContinuation!();
      }
      const failure = scenario === "received-partial" || scenario === "failed-rows"
        ? chart.getByText("통신 오류 · 부분 자료 기준", { exact: true }) : page.getByText(/합성 첫 실패/).first();
      await expect(failure).toBeVisible();
      await failure.evaluate(node => {
        const samples = [node?.textContent];
        (window as any).__recoveryNotices = samples;
        new MutationObserver(() => { if (node?.textContent !== samples.at(-1)) samples.push(node?.textContent); })
          .observe(node!.parentElement!, { subtree: true, childList: true, characterData: true });
      });
      const advance = async (ms: number) => { await page.clock.runFor(ms); await page.waitForTimeout(30); };
      if (scenario === "exhausted") {
        for (const [delay, expected] of [[5100, 2], [15100, 3], [45100, 4]]) {
          await advance(delay);
          await expect.poll(() => attempts).toBe(expected);
          await expect(failure).toBeVisible();
          await expect(chart).toHaveAttribute("data-desk-chart-count", "0");
        }
        const notices = await page.evaluate(() => (window as any).__recoveryNotices);
        expect(notices).toHaveLength(1);
        evidence.push({ scenario, notices, retries: calls.slice(1) });
        await advance(market === "kr" ? 56000 : 116000);
        await expect.poll(() => attempts).toBe(5);
        expect(calls.at(-1)?.validation).toBeNull(); // zero bars => full acquisition, not retain-only periodic
      } else if (scenario === "hidden") {
        await page.evaluate(() => { Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" }); document.dispatchEvent(new Event("visibilitychange")); });
        await advance(66000);
        expect(attempts).toBe(1);
        await page.evaluate(() => { Object.defineProperty(document, "visibilityState", { configurable: true, value: "visible" }); document.dispatchEvent(new Event("visibilitychange")); });
        await expect.poll(() => attempts).toBe(2);
      } else {
        await advance(4400);
        expect(attempts).toBe(1);
        await expect(failure).toBeVisible();
        expect(await page.evaluate(() => (window as any).__recoveryNotices)).toHaveLength(1);
        await advance(1000);
        await expect.poll(() => attempts).toBe(2);
      }
      await expect(chart).toHaveAttribute("data-desk-chart-count", "5");
      await expect(page.getByText(/합성 첫 실패/)).toHaveCount(0);
      await expect(chart.getByText("통신 오류 · 부분 자료 기준", { exact: true })).toHaveCount(0);
      evidence.push({ scenario, calls, count: await chart.getAttribute("data-desk-chart-count") });
    } finally {
      mkdirSync(output, { recursive: true });
      writeFileSync(path.join(output, `chart-recovery-${market}-${scenario}-calls.json`), JSON.stringify({attempts,calls,text:await page.locator("body").innerText()}, null, 2));
      releaseContinuation!(); await page.unrouteAll({ behavior: "ignoreErrors" }); await page.close(); }
  }
  mkdirSync(output, { recursive: true });
  writeFileSync(path.join(output, `chart-recovery-${market}.json`), JSON.stringify(evidence, null, 2));
});
