import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import { brokerCapabilities } from "../support/broker-capabilities.generated";

test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH }, video: "off" });

test("WTS-PREVIEW-ENTRY: entry is quiet; quantity input requests a blocked preview", async ({ page, isMobile }, testInfo) => {
  const requests: { method: string; path: string; blocked: boolean }[] = [];
  const root = process.env.N13_ARTIFACT_DIR!;
  const shots = path.join(root, "shots");
  mkdirSync(shots, { recursive: true });
  // Capture pathname only. All non-GET/HEAD requests are aborted, including preview.
  page.on("request", request => {
    const method = request.method();
    requests.push({ method, path: new URL(request.url()).pathname, blocked: !["GET", "HEAD"].includes(method) });
  });
  await page.route("**/*", route => !["GET", "HEAD"].includes(route.request().method())
    ? route.abort("blockedbyclient") : route.fallback());
  await page.route("**/api/auth/status", route => route.fulfill({
    json: { authenticated: true, mode: "prod", cooldown_remaining: 0 },
  }));
  await page.route("**/api/domestic-stock/order/capability?*", route => route.fulfill({ json: {
    broker: "kis", profile: "prod", stock_code: "005930", action: "BUY",
    broker_capabilities: brokerCapabilities("kis"), routing_mode: "sor_supported",
    allowed_venues: ["SOR"], default_venue: "SOR", capability_revision: "preview-entry-fixture",
    basis: "confirmed", calendar_state: "KnownOpen",
  } }));
  const previews = () => requests.filter(request => request.path.endsWith("/order/preview"));
  try {
    await page.goto("/trading/markets", { waitUntil: "domcontentloaded" });
    await expect(page.getByTestId("market-desk")).toBeVisible();
    if (isMobile) {
      await page.locator("button[data-desk-symbol]").first().click();
      await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
    }
    // Includes initial quote seed and the next capability poll (5 seconds).
    await page.waitForTimeout(6000);
    expect(previews()).toHaveLength(0);
    if (isMobile) await page.getByTestId("desk-mobile-cta").getByRole("button", { name: "매수", exact: true }).click();
    await expect(page.getByTestId("order-venue")).toContainText("주문 정보 입력 필요");
    const quantity = page.getByPlaceholder("주문 수량");
    const panel = page.locator(".ds-card").filter({ has: quantity }).last();
    await panel.screenshot({ path: path.join(shots, `${testInfo.project.name}-entry.png`) });
    const entryRequests = [...requests];
    await quantity.fill("2");
    await expect.poll(() => previews().length).toBe(1);
    await expect(page.getByTestId("order-venue")).toContainText("거래소 확인 실패");
    expect(previews().every(request => request.blocked)).toBe(true);
    await panel.screenshot({ path: path.join(shots, `${testInfo.project.name}-input.png`) });
    writeFileSync(path.join(root, `${testInfo.project.name}-requests.json`), JSON.stringify({ entryRequests, requests }, null, 2));
  } finally {
    writeFileSync(path.join(root, `${testInfo.project.name}-all-requests.json`), JSON.stringify(requests, null, 2));
  }
});
