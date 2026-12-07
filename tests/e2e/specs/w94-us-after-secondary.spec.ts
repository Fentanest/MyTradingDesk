import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";

import { expect, test } from "../support/n13-offline";

/**
 * W94 D505 — 미장 휴장 화면에서 관심 종목 줄의 애프터마켓 마지막 관측 보조 표기.
 *
 * 실제 `/markets/overseas-stock` 화면을 띄우고, last-known-prices 응답만 모킹한다
 * (AAPL=observed, NVDA=absent, MSFT=stale). page.clock 으로 30초 배경 갱신을 여러
 * 회차 통과시키면서 매 시점 `[data-desk-symbol]` 줄 텍스트를 타임라인으로 기록해
 * 문구 변화 0회(깜빡임 0)를 검증한다.
 */
test.use({ video: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const artifactDir = process.env.N13_ARTIFACT_DIR ?? "/tmp/n13-step1-artifacts";
const generation = "a".repeat(64);
const CLOCK = new Date("2026-12-05T02:00:00Z"); // Fri 2026-12-04 21:00 ET — 휴장

const WATCHLIST = {
  status: "success",
  data: {
    market: "overseas",
    configured: true,
    count: 3,
    entries: [
      { symbol: "AAPL", name: "Apple", exchange: "NAS" },
      { symbol: "NVDA", name: "NVIDIA", exchange: "NAS" },
      { symbol: "MSFT", name: "Microsoft", exchange: "NAS" },
    ],
  },
};

function authority() {
  const asOf = Math.floor(CLOCK.getTime() / 1_000);
  return {
    schema_version: 1, market: "us", exchange: "NAS", state: "closed",
    reason: "calendar_closed", as_of: asOf, valid_until: asOf + 25,
    active_session: null, trading_date: "2026-12-04", session_start_ts: null,
    calendar_state: "confirmed_closed", basis: "confirmed",
    slot_generation: generation, calendar_generation: generation, authority_generation: generation,
    server_remaining_ms: 24_000,
  };
}

function quote(symbol: string) {
  const base = {
    kind: "snapshot", market: "us", symbol, quote_axis: "regular", price: 345.87,
    source: "daily_close", price_date: "2026-12-04", quoted_at: null,
    observed_at: "2026-12-05T01:00:00Z", stale_reason: "official_daily_close", durable_at: null,
    requested_axis: "regular", requested_axis_open: false, requested_axis_date: "2026-12-04",
  };
  if (symbol === "AAPL") {
    return { ...base, secondary_observation: {
      session: "after", price: 243.12, price_date: "2026-12-04", quoted_at: "2026-12-05T00:59:58Z",
      source: "feed_snapshot", status: "observed",
    } };
  }
  if (symbol === "MSFT") {
    return { ...base, price: 421.6, secondary_observation: {
      session: "after", price: null, quoted_at: null, status: "stale",
    } };
  }
  return { ...base, price: 182.4, secondary_observation: {
    session: "after", price: null, quoted_at: null, status: "absent",
  } };
}

test("W94 미장 휴장 관심 종목 줄 애프터 보조 표기는 배경 갱신에서 깜빡이지 않는다", async ({ page }, testInfo) => {
  await page.clock.install({ time: CLOCK });
  await page.route("**/api/markets/watchlists/overseas**", route => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(WATCHLIST) }));
  for (const pattern of ["**/api/markets/session-authority**", "**/api/markets/overseas/session-authority**"]) {
    await page.route(pattern, route => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(authority()) }));
  }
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
      status: 200, contentType: "application/json",
      body: JSON.stringify({
        source: "ls-last-known", market: "us", quote_axis: "regular",
        quotes: codes.map(quote),
        states: Object.fromEntries(codes.map(symbol => [symbol, { subscription_state: "closed_session", data_state: "unavailable" }])),
      }),
    });
  });

  await page.goto(`${gateway}/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  await expect.poll(() => [storedRequests, bootstrapRequests]).toEqual([1, 1]);
  await expect(page.locator("[data-desk-us-authority-state]")).toHaveAttribute("data-desk-us-authority-state", "closed");
  const row = (code: string) => page.locator(`[data-desk-symbol="${code}"]`);
  await expect(row("AAPL")).toContainText("애프터 마지막 243.12 · 12-04 19:59:58 ET");
  await expect(row("NVDA")).toContainText("애프터 마지막 · -");
  await expect(row("MSFT")).toContainText("애프터 마지막 · -");
  await expect(row("AAPL").locator("[data-desk-secondary-quote]")).toHaveText(" / 애프터 마지막 243.12 · 12-04 19:59:58 ET");

  const readTimeline = () => page.evaluate(() => Object.fromEntries(
    Array.from(document.querySelectorAll<HTMLElement>("[data-desk-symbol]")).map(node => [
      node.getAttribute("data-desk-symbol") ?? "",
      (node.textContent ?? "").replace(/\s+/g, " ").trim(),
    ]),
  ));
  const timeline: { cycle: number; at: string; rows: Record<string, string> }[] = [];
  // 배경 갱신 중 줄 문구가 실제로 바뀐 횟수를 DOM 변이로 직접 센다(0이어야 한다).
  await page.evaluate(() => {
    const host = window as unknown as { __w94Changes: string[]; __w94Last: Record<string, string> };
    host.__w94Changes = [];
    host.__w94Last = {};
    const read = () => Object.fromEntries(Array.from(document.querySelectorAll<HTMLElement>("[data-desk-symbol]")).map(node => [
      node.getAttribute("data-desk-symbol") ?? "", (node.textContent ?? "").replace(/\s+/g, " ").trim(),
    ]));
    host.__w94Last = read();
    const observer = new MutationObserver(() => {
      const rows = read();
      for (const [code, text] of Object.entries(rows)) {
        if (host.__w94Last[code] !== text) host.__w94Changes.push(`${code}: ${host.__w94Last[code] ?? ""} => ${text}`);
      }
      host.__w94Last = rows;
    });
    observer.observe(document.body, { subtree: true, childList: true, characterData: true });
    (window as unknown as { __w94Observer: MutationObserver }).__w94Observer = observer;
  });
  timeline.push({ cycle: 0, at: CLOCK.toISOString(), rows: await readTimeline() });

  for (let cycle = 1; cycle <= 5; cycle += 1) {
    const before = bootstrapRequests;
    // 1초 단위로 진행해 권위 갱신(만료 24초)이 30초 점프 사이에 실제로 적용되게 한다.
    for (let tick = 0; tick < 30; tick += 1) await page.clock.fastForward(1_000);
    await expect.poll(() => bootstrapRequests, { message: `cycle ${cycle} background refresh` }).toBeGreaterThan(before);
    // 요청·렌더가 끝난 뒤의 줄 텍스트를 기록한다.
    await expect.poll(async () => {
      const first = [storedRequests, bootstrapRequests].join(",");
      await new Promise((resolve) => setTimeout(resolve, 150));
      return [storedRequests, bootstrapRequests].join(",") === first;
    }).toBe(true);
    timeline.push({ cycle, at: new Date(CLOCK.getTime() + cycle * 30_000).toISOString(), rows: await readTimeline() });
  }
  const changes = await page.evaluate(() => {
    const host = window as unknown as { __w94Changes: string[]; __w94Observer: MutationObserver };
    host.__w94Observer.disconnect();
    return host.__w94Changes;
  });
  expect(changes, "배경 갱신 중 관심 종목 줄 문구 변화").toEqual([]);

  for (const step of timeline) assertRowsEqual(step.rows, timeline[0].rows);
  expect(timeline[0].rows.AAPL).toContain("정규장 종가 · 2026-12-04");
  expect(timeline[0].rows.AAPL).toContain("애프터 마지막 243.12 · 12-04 19:59:58 ET");
  expect(timeline[0].rows.NVDA).toContain("애프터 마지막 · -");
  expect(timeline[0].rows.MSFT).toContain("애프터 마지막 · -");

  const dir = path.join(artifactDir, testInfo.project.name);
  mkdirSync(dir, { recursive: true });
  writeFileSync(path.join(dir, "w94-us-after-timeline.json"), `${JSON.stringify(timeline, null, 2)}\n`);
  await page.screenshot({ path: path.join(dir, "w94-us-after-secondary.png"), fullPage: true });
});

function assertRowsEqual(actual: Record<string, string>, expected: Record<string, string>) {
  expect(actual).toEqual(expected);
}
