/** N1: a forming period bar reaches the index chart in both markets as the same
 * "closed bars + one marked forming bar" series, and the screen says so. Fake server only. */
import { mkdirSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import { installIndicesFixture, DAILY } from "../support/n13-u9-fixture";
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const artifacts = process.env.N13_ARTIFACT_DIR ?? "/tmp/n1-forming-artifacts";

test("N1 forming bar is shown and labeled in domestic and overseas period charts", async ({ page }) => {
  const errors: string[] = [];
  page.on("pageerror", e => errors.push(e.message));
  await page.clock.setFixedTime(new Date("2026-09-07T03:00:00Z"));
  await installIndicesFixture(page, { forming: true });
  await page.goto(`${gateway}/trading/markets/indices`, { waitUntil: "networkidle" });
  const state = page.getByTestId("indices-data-state"), chart = page.locator(".ds-indices-chart");
  const kospi = chart.locator('[data-series-key="major:kospi"]');
  await expect(page.getByText("기준일 시세", { exact: true })).toBeVisible();
  await expect(chart.locator("[data-series-key]")).toHaveCount(2);
  await page.getByRole("button", { name: "월", exact: true }).click();
  await expect(kospi).toHaveAttribute("data-series-last-time", String(Date.parse("2026-09-01T00:00:00Z") / 1000));
  await expect(state).toContainText("진행 중인 기간 봉은 확정 전 값");
  mkdirSync(artifacts, { recursive: true });
  const log = [`국장 월 · ${await state.innerText()}`];
  await page.screenshot({ path: path.join(artifacts, "kr-month-forming.png") });
  await page.getByRole("button", { name: /^S&P 500 미국 대형주/ }).click();
  await page.getByRole("button", { name: "일", exact: true }).click();
  const spx = chart.locator('[data-series-key="major:spx"]');
  await expect(spx).toHaveAttribute("data-series-last-time", String(DAILY + 86400));
  await expect(state).toContainText("진행 중인 기간 봉은 확정 전 값");
  log.push(`미장 일 · ${await state.innerText()}`);
  await page.screenshot({ path: path.join(artifacts, "us-day-forming.png") });
  // 배경 갱신 중에도 안내 문구가 깜빡이지 않는다: 3초간 0.5초 간격으로 같은 문구.
  const samples = new Set<string>();
  for (let i = 0; i < 6; i++) { samples.add(await state.innerText()); await page.waitForTimeout(500); }
  expect([...samples]).toHaveLength(1);
  console.log(log.join("\n"), `· 표본 6회 문구 변화 ${samples.size}종`);
  expect(errors).toEqual([]);
});
