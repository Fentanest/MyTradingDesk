import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test, expect } from "../support/n13-offline";

const panels = JSON.parse(readFileSync(path.resolve(__dirname, "../fixtures/disclosure-ratios.json"), "utf8"));
const output = process.env.N13_ARTIFACT_DIR!;
const before = process.env.WTS_FIN_RATIOS_BEFORE === "1";
test.use({ video: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

test("WTS-FIN-RATIOS 공시 비율·기준과 30초 문구 안정성 국장·미장", async ({ page }) => {
  test.setTimeout(150_000);
  mkdirSync(path.join(output, "shots"), { recursive: true });
  const requests: Record<string, number> = {};
  await page.route("**/api/context/**", route => {
    const url = new URL(route.request().url());
    const market = url.pathname.includes("/us/") ? "us" : "kr";
    if (url.pathname.endsWith("/financials")) {
      requests[market] = (requests[market] ?? 0) + 1;
      return route.fulfill({ json: { status: "ok", markdown: "", meta: { statement_history_groups: [
        { id: "income_annual", granularity: "annual", periods: [!before && market === "kr" ? "사업연도 2025" : "2025"], series: [], rows: [{ label: "매출액", values: [200] }, { label: "영업이익", values: [40] }, { label: "순이익", values: [20] }] }, panels[market],
      ] } } });
    }
    return route.fulfill({ json: { status: "empty", markdown: "", meta: {} } });
  });
  for (const market of ["kr", "us"]) {
    await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets${market === "us" ? "/overseas-stock" : ""}`);
    await page.getByRole("button", { name: "종목 정보", exact: true }).click();
    const card = page.locator(".ds-card").filter({ has: page.getByText("재무 요약", { exact: true }) }).first();
    await expect(card.getByText(!before && market === "kr" ? "매출액 (사업연도 2025)" : "매출액 (2025)", { exact: true })).toBeVisible();
    await card.scrollIntoViewIfNeeded();
    if (!before) {
      const basis = card.locator("[data-disclosure-ratio-basis]");
      await expect(basis).toContainText(market === "kr" ? "사업연도 2025 · 사업보고서 · OpenDART · KRW · 연결" : "연간 2024-09-28 ~ 2025-09-27 · 10-K · SEC · USD · 연결");
      await expect(card.getByRole("row", { name: /^ROE / })).toContainText("10.00%");
      const valueCell = await card.getByRole("row", { name: /^ROE / }).locator("td").nth(1).boundingBox();
      const cardBox = await card.boundingBox();
      expect(valueCell!.x + valueCell!.width).toBeLessThanOrEqual(cardBox!.x + cardBox!.width);
      await expect(card.getByRole("row", { name: /^ROA / })).toContainText("5.00%");
      await expect(card.getByRole("row", { name: /^부채비율 / })).toContainText("100.00%");
      await expect(card.getByRole("row", { name: /^매출액 증가율 / })).toContainText("100.00%");
      for (const label of ["매출액", "영업이익", "순이익"]) {
        await expect(card.getByRole("row").filter({ has: page.getByText(`${label} (${market === "kr" ? "사업연도 2025" : "2025"})`, { exact: true }) }).locator("td").nth(2)).toHaveText("+100.0%");
      }
      await expect(card.getByRole("row", { name: /^당좌비율 / }).locator("td").nth(1)).toHaveText("-");
      // 안내 문구와 결손/값 행을 매 프레임 관측: 배경 시세 폴 중 30초 변화 0.
      const stability = await card.evaluate(async element => {
        const text = () => element.textContent;
        let previous = text(), changes = 0;
        const observer = new MutationObserver(() => { const current = text(); if (current !== previous) changes++; previous = current; });
        observer.observe(element, { subtree: true, childList: true, characterData: true });
        const started = performance.now();
        await new Promise(resolve => setTimeout(resolve, 30_000));
        observer.disconnect();
        return { changes, elapsedMs: performance.now() - started, text: previous };
      });
      writeFileSync(path.join(output, `stability-${market}.json`), JSON.stringify(stability, null, 2));
      expect(stability.changes).toBe(0);
      expect(stability.elapsedMs).toBeGreaterThanOrEqual(30_000);
    } else await expect(card.getByText("ROE", { exact: true })).toHaveCount(0);
    await card.screenshot({ path: path.join(output, "shots", `${before ? "before" : "after"}-${market}.png`) });
    expect(requests[market]).toBe(1); // 재무/종목정보 도메인이 한 financials 응답 공유.
  }
});
