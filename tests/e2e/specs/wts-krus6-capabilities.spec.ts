import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL!;
const artifactDir = process.env.N13_ARTIFACT_DIR!;
const captureBefore = process.env.K6_CAPTURE_BEFORE === "1";
if (process.env.K6_BROWSER_EXECUTABLE) test.use({ launchOptions: { executablePath: process.env.K6_BROWSER_EXECUTABLE } });

for (const cancel of [true, false]) {
  test(`K6-A ${cancel ? "full" : "slicing-only"}: same capabilities across markets`, async ({ page }) => {
    const capability = { slicing: true, cancel, venue_candidates: cancel ? ["KRX", "NXT"] : [] };
    const requests: string[] = [];
    const reads: string[] = [];
    page.on("request", request => {
      if (request.method() !== "GET") requests.push(`${request.method()} ${new URL(request.url()).pathname}`);
    });
    await page.route("**/api/auto-trading/**/execution-capabilities?*", async route => {
      reads.push(new URL(route.request().url()).searchParams.get("market")!);
      await route.fulfill({ json: { status: "success", data: capability } });
    });
    await page.route("**/api/auto-trading/**/dashboard?*", route => route.fulfill({ json: {
      status: "success", data: { jobs: [], stocks: [], kill_switch: false,
        settings: {}, account: {}, performance: {}, account_sources: [], portfolio_positions: [], equity_tail: [] },
    } }));
    await page.route("**/api/execution/providers", route => route.fulfill({ json: {
      providers: [{ provider: "kis", label: "한국투자증권", profiles: ["prod"], fill_kind: "native" }],
      default_provider: "kis", default_profile: "prod",
    } }));
    await page.route("**/api/symbols/search?*", route => route.fulfill({ json: {
      items: [{ code: "005930", name: "삼성전자", exchange: "kospi", exchange_name: "KOSPI" }],
      total: 1, status: "success",
    } }));
    await page.route("**/api/overseas/**", route => route.fulfill({ json: { status: "success", entries: [], items: [], data: [] } }));
    // The overseas search adapter has a different wire shape; both are mock reads.
    await page.route("**/api/symbols/overseas/search?*", route => route.fulfill({ json: {
      items: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }], total: 1,
    } }));
    await page.goto(`${gateway}/trading/watch-bot`, { waitUntil: "networkidle" });
    await page.getByRole("button", { name: "새 작업", exact: true }).click();
    const dialog = page.getByRole("dialog");
    const measurements: unknown[] = [];
    for (const market of ["kr", "us"] as const) {
      await dialog.getByRole("button", { name: "2. 감시 종목", exact: true }).click();
      if (market === "us") await dialog.getByRole("button", { name: "삼성전자 제거", exact: true }).click();
      await dialog.getByPlaceholder("국장·미장 종목명·코드 검색").fill(market === "kr" ? "005930" : "AAPL");
      await dialog.getByRole("button", { name: market === "kr" ? /삼성전자.*005930/ : /Apple.*AAPL/ }).first().click();
      await dialog.getByRole("button", { name: "5. 비용·주문", exact: true }).click();
      await dialog.getByText("고급 주문 설정 (기본값으로 충분합니다)", { exact: true }).click();
      const timeout = dialog.getByLabel("지정가 미체결 대기 시간(초)", { exact: false });
      if (!captureBefore) {
        await expect(dialog.getByLabel("분할 실행", { exact: false })).toBeVisible();
        await expect(timeout).toHaveCount(cancel ? 1 : 0);
        await expect(dialog.getByLabel("주문 거래소", { exact: false })).toHaveCount(cancel ? 1 : 0);
        const slicing = dialog.getByLabel("분할 실행", { exact: false });
        if (market === "kr") {
          await slicing.selectOption("twap");
          if (cancel) {
            await dialog.getByLabel("주문 가격", { exact: false }).selectOption("limit");
            await timeout.fill("60");
            await dialog.getByLabel("주문 거래소", { exact: false }).selectOption("best_explicit");
          }
        } else {
          await expect(slicing).toHaveValue("twap");
          if (cancel) {
            await expect(timeout).toHaveValue("60");
            await expect(dialog.getByLabel("주문 거래소", { exact: false })).toHaveValue("best_explicit");
          }
        }
      }
      const screenshotDir = path.join(artifactDir, "screenshots");
      mkdirSync(screenshotDir, { recursive: true });
      await dialog.screenshot({ path: path.join(screenshotDir, `${captureBefore ? "before" : "after"}-${cancel ? "full" : "slicing-only"}-${market}.png`) });
      measurements.push({ market, timeout: await timeout.count(), slicing: await dialog.getByLabel("분할 실행", { exact: false }).count() });
    }
    expect(requests).toEqual([]);
    if (!captureBefore) expect(reads).toEqual(["kr", "us"]);
    writeFileSync(path.join(artifactDir, `${cancel ? "full" : "slicing-only"}-measurements.json`), JSON.stringify({ captureBefore, measurements, reads, mutations: requests }, null, 2));
  });
}
