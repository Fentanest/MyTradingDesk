import { mkdirSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import { installIndicesFixture } from "../support/n13-u9-fixture";

test.use({ launchOptions: { executablePath: process.env.B5_CHROMIUM_PATH } });

test("B5 index workbench KR and US light captures", async ({ page }) => {
  if (process.env.B5_VERIFY_AFTER === "1") await page.clock.install();
  await page.addInitScript(() => localStorage.setItem("ds-theme", "light"));
  await installIndicesFixture(page);
  await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets/indices`, { waitUntil: "networkidle" });
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  const capture = path.join(process.env.N13_ARTIFACT_DIR!, "b5-captures");
  mkdirSync(capture, { recursive: true });
  for (const [market, name] of [["kr", /^KOSPI 코스피 종합/], ["us", /^S&P 500 미국 대형주/]] as const) {
    await page.getByRole("button", { name }).click();
    await expect(page.locator(`.ds-indices-chart [data-series-key="major:${market === "kr" ? "kospi" : "spx"}"]`)).toBeAttached();
    await page.screenshot({ path: path.join(capture, `${market}-light-1440.png`), fullPage: true });
  }
  if (process.env.B5_VERIFY_AFTER === "1") {
    await expect(page.getByText(/^최근 조회 ·/)).toBeVisible();
    const dow = page.getByRole("button", { name: /^Dow Jones 다우 산업평균/ });
    await expect(dow).toContainText("5,502.00");
    await page.route("**/index-quote/.DJI", route => route.fulfill({ status: 503, contentType: "application/json", body: '{}' }));
    await page.clock.fastForward(60_000);
    await expect(page.getByText(/^시세 5\/6 ·/)).toBeVisible();
    await expect(dow).toContainText("5,502.00");
    await expect(dow).toContainText("미국 · 지연");
    await page.screenshot({ path: path.join(capture, "partial-retained.png"), fullPage: true });
  }
});
