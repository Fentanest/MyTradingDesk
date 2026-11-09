import path from "node:path";
import { mkdirSync } from "node:fs";
import { expect, test } from "../support/n13-offline";
const screens = [
  ["builder", "/trading/builder", "전략 가져오기"],
  ["kr-desk", "/trading/markets", "국내 주식 데스크"],
  ["us-desk", "/trading/markets/overseas-stock", "미국 주식 데스크"],
  ["portfolio", "/trading/portfolio", "포트폴리오"],
  ["pricing", "/trading/settings", "설정"],
  ["watchlist", "/trading/markets/watchlist", "국내 주식 구독"],
  ["investor", "/trading/markets/investor-aggregates", "투자자"],
  ["system", "/trading/system/status", "시스템"],
] as const;
for (const [name, url, text] of screens) {
  test(`QA-W-FIX-T 문구 캡처 ${name}`, async ({ page }) => {
    // Resolved inside the test so plain `playwright test --list` can load this file.
    const shots = path.join(process.env.N13_ARTIFACT_DIR!, "shots");
    mkdirSync(shots, { recursive: true });
    // These seven read paths are absent from the shared offline fixture.
    // Own each explicitly as a failed read; unknown requests remain blocked.
    const readPaths = new Set(["/api/portfolio/public-performance", "/api/portfolio/snapshots", "/api/portfolio/overview", "/api/portfolio/pricing/settings", "/api/markets/investor-daily-trend", "/api/markets/realtime/keys", "/api/system/status"]);
    await page.route("**/api/**", route => {
      if (route.request().method() !== "GET" || !readPaths.has(new URL(route.request().url()).pathname)) return route.fallback();
      return route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ code: "service_unavailable", message: "자료를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", details: null }) });
    });
    await page.goto(url, { waitUntil: "networkidle" });
    // The mobile rail shows a short label; the full desk name stays the link's accessible name.
    await expect(page.getByText(text, { exact: false }).or(page.getByRole("link", { name: text })).filter({ visible: true }).first()).toBeVisible();
    if (name === "builder") {
      await expect(page.getByText("전략 작성과 수정은 백테스트에서 합니다.", { exact: false })).toBeVisible();
      await expect(page.getByLabel("YAML 파일", { exact: true })).toBeVisible();
      await expect(page.getByLabel("YAML 붙여넣기", { exact: true })).toBeVisible();
      await expect(page.getByRole("button", { name: "YAML 검사", exact: true })).toBeDisabled();
      await expect(page.getByRole("region", { name: "가져온 전략 목록" })).toBeVisible();
      await expect(page.getByRole("button", { name: "전략 설정 내용 보기", exact: true })).toHaveCount(0);
      await expect(page.getByRole("button", { name: "새 전략", exact: true })).toHaveCount(0);
      await expect(page.getByRole("tab")).toHaveCount(0);
    }
    await page.screenshot({ path: path.join(shots, `${name}.png`), fullPage: true });
  });
}
