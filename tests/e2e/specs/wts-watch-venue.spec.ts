/** Synthetic membership only: AAPL/NYS is a navigation counterexample, not a listing claim. */
import { test, expect } from "../support/n13-offline";
import { writeFileSync } from "node:fs";
import path from "node:path";

const gateway = process.env.WEB_GATEWAY_URL!;
const artifacts = process.env.N13_ARTIFACT_DIR!;
const before = process.env.WATCH_VENUE_BEFORE === "1";
test.use({ serviceWorkers: "block", ...(process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH ? {
  launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH },
} : {}) });

test("same symbol different venue and empty community chips", async ({ page, isMobile }, info) => {
  test.setTimeout(120_000);
  const entries = [
    { symbol: "AAPL", name: "애플", exchange: "NAS" },
    { symbol: "AAPL", name: "애플", exchange: "NYS" },
  ];
  const queries: string[] = [];
  page.on("request", req => { if (req.url().includes("/candles/AAPL")) queries.push(req.url()); });
  const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/markets/watchlists/overseas", r => r.fulfill(json({ status: "success", data: { entries } })));
  await page.route("**/api/markets/overseas/session-authority?*", r => {
    const now = Math.floor(Date.now() / 1000);
    return r.fulfill(json({ schema_version: 1, market: "us", exchange: new URL(r.request().url()).searchParams.get("exchange"),
      state: "closed", reason: "fixture_closed", as_of: now, valid_until: now + 30, active_session: null,
      trading_date: null, session_start_ts: null, calendar_state: "confirmed_closed", basis: "confirmed",
      slot_generation: "a".repeat(64), calendar_generation: "b".repeat(64), authority_generation: "c".repeat(64) }));
  });
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  const rows = page.locator("[data-desk-symbol='AAPL']");
  await expect(rows).toHaveCount(2);
  const selections: unknown[] = [];
  for (const index of [0, 1]) {
    await rows.nth(index).click();
    if (!before) {
      const label = index === 0 ? "나스닥" : "뉴욕";
      await expect(page.locator("[data-desk-selected-code]")).toContainText(label);
      await expect.poll(() => queries.some(q => new URL(q).searchParams.get("exchange") === (index === 0 ? "NAS" : "NYS"))).toBe(true);
      if (!isMobile) await expect(page.locator(".ds-nav-row--active[data-desk-symbol]")).toHaveCount(1);
    }
    selections.push({ index, selected: await page.locator("[data-desk-selected-code]").textContent(), active: await page.locator(".ds-nav-row--active[data-desk-symbol]").count() });
    await page.screenshot({ path: path.join(artifacts, `${info.project.name}-${before ? "before" : "after"}-venue-${index}.png`) });
    if (isMobile) await page.getByRole("button", { name: "관심 종목으로 돌아가기" }).click();
  }
  await page.route("**/api/context/kr/*/community?*", r => r.fulfill(json({ market: "kr", ticker: "005930", status: "ok",
    sources: [{ source: "toss", status: "ok" }], markdown: `## Toss Securities community\n### 합성 커뮤니티 글\n- Author: 시험 작성자\n- Topic: 코웨이\n- Holding status: None\n- Link: https://www.tossinvest.com/community/test\n- Content excerpt: 빈 보유 상태는 표시하지 않습니다.` })));
  await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
  if (isMobile) {
    await page.locator("[data-desk-symbol='005930']").click();
    await page.getByRole("button", { name: "더보기", exact: true }).click();
  }
  await page.getByRole("button", { name: "커뮤니티", exact: true }).click();
  await expect(page.getByText("합성 커뮤니티 글", { exact: true })).toBeVisible();
  await expect(page.getByText("None", { exact: true })).toHaveCount(before ? 1 : 0);
  await expect(page.getByText("코웨이", { exact: true })).toBeVisible();
  await page.screenshot({ path: path.join(artifacts, `${info.project.name}-${before ? "before" : "after"}-community.png`) });
  writeFileSync(path.join(artifacts, `${info.project.name}-${before ? "before" : "after"}-navigation.json`), JSON.stringify({ entries, selections, queries }, null, 2));
  if (!before) {
    // All writes are page-local fixtures. The legacy row must survive another row's removal verbatim.
    const legacy = { symbol: "IBM", name: "기존 종목", legacy_marker: "keep" };
    let stored: unknown[] = [...entries, legacy];
    let saved: unknown[] | undefined;
    await page.route("**/api/markets/watchlists/overseas", r => {
      if (r.request().method() === "POST") {
        saved = r.request().postDataJSON().entries;
        stored = saved!;
      }
      return r.fulfill(json({ status: "success", data: { configured: true, entries: stored } }));
    });
    await page.goto(`${gateway}/trading/markets/watchlist`, { waitUntil: "domcontentloaded" });
    await page.getByRole("button", { name: "미국 주식 구독", exact: true }).click();
    const settingsRows = page.locator(isMobile ? '[data-testid="watchlist-mobile-rows"] li' : "tbody tr");
    await expect(settingsRows).toHaveCount(3);
    await settingsRows.filter({ hasText: "뉴욕" }).getByRole("button", { name: "애플 구독 제거" }).click();
    await expect(settingsRows).toHaveCount(2);
    expect(saved).toHaveLength(2);
    expect(saved).toContainEqual(legacy);
    expect(saved).toContainEqual(expect.objectContaining({ symbol: "AAPL", exchange: "NAS" }));
    writeFileSync(path.join(artifacts, `${info.project.name}-settings-payload.json`), JSON.stringify(saved, null, 2));
  }
});
