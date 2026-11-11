import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test, expect } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL!;
const artifacts = process.env.N13_ARTIFACT_DIR!;
const phase = process.env.WTS_TEXT_PHASE ?? "after";
test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH }, video: "off", serviceWorkers: "block" });

test("WTS-ENDUSER-TEXT: shared desks show VI only when active", async ({ page, isMobile }, testInfo) => {
  test.setTimeout(120_000);
  const shots = path.join(artifacts, "shots");
  mkdirSync(shots, { recursive: true });
  const requests: { method: string; path: string }[] = [];
  page.on("request", request => requests.push({ method: request.method(), path: new URL(request.url()).pathname }));
  await page.route("**/*", route => {const req=route.request();if(req.method()==="POST" && new URL(req.url()).pathname==="/api/markets/realtime/minute-candles/cancel"){expect(req.postDataJSON().request_id).toMatch(/.+/);return route.fallback();}return ["GET", "HEAD"].includes(req.method()) ? route.fallback() : route.abort("blockedbyclient");});
  await page.route("**/api/auth/status", route => route.fulfill({ json: { authenticated: true, mode: "prod", cooldown_remaining: 0 } }));
  await page.addInitScript(() => localStorage.setItem("ds-theme", "light"));
  for (const market of isMobile ? ["kr"] : ["kr", "us"]) {
    await page.goto(`${gateway}/trading/markets${market === "us" ? "/overseas-stock" : ""}`, { waitUntil: "domcontentloaded" });
    await expect(page.getByTestId("market-desk")).toBeVisible({ timeout: 30_000 });
    if (isMobile) {
      await page.locator("button[data-desk-symbol]").first().click();
      await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
    }
    await expect(page.locator("[data-desk-selected-code]").first()).not.toHaveAttribute("data-desk-selected-code", "");
    await page.waitForTimeout(1500);
    if (phase === "after") {
      await expect(page.getByText("VI 실시간 미검증", { exact: true })).toHaveCount(0);
      await expect(page.getByText(/^자료 \d+\/\d+ 연결$/)).toHaveCount(0);
      await expect(page.getByText("차트 세션 미분리", { exact: true })).toHaveCount(0);
    }
    else if (market === "kr") await expect(page.getByText("VI 실시간 미검증", { exact: true }).first()).toBeVisible();
    await page.screenshot({ path: path.join(shots, `${phase}-${market}-${isMobile ? "mobile" : "1440-light"}.png`), fullPage: true });
    writeFileSync(path.join(artifacts, `${phase}-${market}-${testInfo.project.name}-text.txt`), await page.locator("body").innerText());
    if (phase === "after" && market === "kr" && !isMobile) {
      await page.route("**/api/markets/realtime/vi", route => route.fulfill({ json: { source: "fixture", active: [{ code: "005930", active: true, kind: "dynamic", time: "100000", trg_price: "80000" }] } }));
      await expect(page.getByText("동적 VI 발동", { exact: true })).toHaveCount(2, { timeout: 20_000 });
      await expect(page.getByText("동적 VI 발동", { exact: true }).first()).toBeVisible();
      await page.screenshot({ path: path.join(shots, "after-kr-active-vi-1440-light.png"), fullPage: true });
    }

  }
  expect(requests.filter(r => !["GET", "HEAD"].includes(r.method) && !(r.method==="POST" && r.path==="/api/markets/realtime/minute-candles/cancel"))).toEqual([]);
  writeFileSync(path.join(artifacts, `${phase}-${testInfo.project.name}-requests.json`), JSON.stringify(requests, null, 2));
});
