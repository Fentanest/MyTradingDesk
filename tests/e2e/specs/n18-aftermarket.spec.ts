import path from "node:path";
import type { Page } from "@playwright/test";
import { test, expect } from "../support/n13-offline";
import {
  installN18AftermarketFixture,
  N18_A0_REASON,
  N18_AFTERMARKET_WARNING,
  type N18AftermarketFixture,
} from "../support/n18-aftermarket-fixture";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const artifactDir = process.env.N13_ARTIFACT_DIR ?? "/tmp/n13-step1-artifacts-n18-a1f-20260919";

test.use({ trace: "on" });

async function openDesk(page: Page, isMobile: boolean) {
  await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
  if (isMobile) {
    await expect(page.getByRole("link", { name: "미장", exact: true })).toBeInViewport({ ratio: 1 });
    await expect(page.getByRole("button", { name: "설정", exact: true })).toBeInViewport({ ratio: 1 });
    await page.locator("button[data-desk-symbol]").first().click();
    await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
  }
  await expect(page.locator("[data-desk-chart-timeframe]")).toBeVisible();
}

async function selectAxis(page: Page, isMobile: boolean, label: "정규장" | "NXT" | "통합") {
  await page.getByRole(isMobile ? "tab" : "button", { name: label, exact: true }).click();
}

async function setTheme(page: Page, theme: "light" | "dark") {
  await page.evaluate((next) => {
    localStorage.setItem("ds-theme", next);
    window.dispatchEvent(new StorageEvent("storage", { key: "ds-theme", newValue: next }));
  }, theme);
  await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
}

async function switchProvider(page: Page, fixture: N18AftermarketFixture, provider: string) {
  const before = fixture.capabilityProviders.length;
  await page.evaluate((next) => {
    localStorage.setItem("execution-broker-provider", next);
    localStorage.setItem("execution-account-profile", "prod");
    window.dispatchEvent(new StorageEvent("storage", { key: "execution-broker-provider", newValue: next }));
  }, provider);
  await expect.poll(() => fixture.capabilityProviders.slice(before).includes(provider)).toBe(true);
}

test("N18 A1F J/NX/UN 안내와 desktop/mobile light/dark 판정 화면", async ({ page, isMobile }, testInfo) => {
  const fixture = await installN18AftermarketFixture(page);
  await page.clock.install({ time: new Date("2026-09-14T09:00:00Z") });
  await openDesk(page, Boolean(isMobile));

  if (!isMobile) {
    await expect(page.getByTestId("domestic-session-label")).toHaveText("KRX + NXT 애프터마켓");
    await expect(page.getByTestId("domestic-session-label")).toHaveAttribute(
      "title",
      "16:00~20:00 KRX와 NXT 애프터마켓 체결이 함께 진행 중입니다.",
    );
	await expect(page.getByTestId("domestic-session-schedule")).toHaveText(
	  "16:00~20:00 KRX와 NXT 애프터마켓 체결이 함께 진행 중입니다.",
	);
	await page.screenshot({
	  path: path.join(artifactDir, `${testInfo.project.name}-n18-aftermarket-schedule.png`),
	  fullPage: true,
	});
  }
  await expect(page.getByTestId("aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);
  await expect(page.locator('[data-desk-expected-source-axis="U"]')).toBeVisible();

  await selectAxis(page, Boolean(isMobile), "NXT");
  await expect(page.getByTestId("aftermarket-support-note")).toHaveCount(0);
  await expect(page.locator('[data-desk-expected-source-axis="N"]')).toBeVisible();

  await selectAxis(page, Boolean(isMobile), "정규장");
  await expect(page.getByTestId("aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);
  await expect(page.locator('[data-desk-expected-source-axis="K"]')).toBeVisible();

  for (const theme of ["light", "dark"] as const) {
    await setTheme(page, theme);
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
    if (isMobile) {
      await expect(page.getByTestId("desk-mobile-symbol")).toBeInViewport();
    } else {
      const desktopTopbar = page.getByTestId("market-desk").locator("header.ds-desk-topbar");
      for (const control of [
        desktopTopbar.locator(".ds-desk-symbol-title"),
        desktopTopbar.getByTestId("domestic-session-label"),
        desktopTopbar.getByTestId("domestic-session-schedule"),
        desktopTopbar.getByTestId("desk-other-market"),
        desktopTopbar.getByRole("link", { name: "투자자 집계", exact: true }),
        desktopTopbar.getByRole("link", { name: "국민연금", exact: true }),
        desktopTopbar.getByRole("link", { name: "캔들 적재", exact: true }),
        desktopTopbar.getByRole("button", { name: "설정", exact: true }),
        desktopTopbar.getByRole("link", { name: "AI 분석 에이전트", exact: true }),
      ]) {
        await expect(control).toBeVisible();
        await expect(control).toBeInViewport({ ratio: 1 });
      }
      expect(await desktopTopbar.evaluate((header) => {
        const bounds = header.getBoundingClientRect();
        return bounds.top >= 0 && bounds.bottom <= window.innerHeight &&
          [...header.children].every((child) => {
            const childBounds = child.getBoundingClientRect();
            return childBounds.top >= bounds.top && childBounds.bottom <= bounds.bottom;
          });
      })).toBe(true);
    }
    await page.screenshot({
      path: path.join(artifactDir, `${testInfo.project.name}-n18-aftermarket-${theme}.png`),
      fullPage: true,
    });
  }
  expect(fixture.executeCalls).toBe(0);
});

test("N18 A1F 시행 전·missing·invalid 및 늦은 이전 축 응답은 선택 축을 복구하지 않음", async ({ page, isMobile }, testInfo) => {
  const fixture = await installN18AftermarketFixture(page);
  fixture.supportMode = "pre_effective";
  fixture.tradingDate = "20260911";
  await page.clock.install({ time: new Date("2026-09-11T09:00:00Z") });
  await openDesk(page, Boolean(isMobile));
  if (!isMobile) {
    await expect(page.getByTestId("domestic-session-label")).toHaveText("NXT 애프터");
    await page.screenshot({
      path: path.join(artifactDir, `${testInfo.project.name}-n18-aftermarket-legacy.png`),
      fullPage: true,
    });
  }
  await expect(page.getByTestId("aftermarket-support-note")).toHaveCount(0);

  fixture.supportMode = "missing";
  fixture.tradingDate = "20260914";
  await selectAxis(page, Boolean(isMobile), "정규장");
  await expect(page.getByTestId("aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);

  fixture.supportMode = "invalid";
  await selectAxis(page, Boolean(isMobile), "통합");
  await expect(page.getByTestId("aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);

  fixture.supportMode = "unavailable";
  await selectAxis(page, Boolean(isMobile), "NXT");
  await expect(page.getByTestId("aftermarket-support-note")).toHaveCount(0);
  const gate = fixture.holdAxis("J");
  await selectAxis(page, Boolean(isMobile), "정규장");
  await expect.poll(() => gate.entered).toBeGreaterThan(0);
  await selectAxis(page, Boolean(isMobile), "NXT");
  await expect(page.locator('[data-desk-expected-source-axis="N"]')).toBeVisible();
  gate.release();
  await expect.poll(() => gate.finished).toBeGreaterThan(0);
  await expect(page.getByTestId("aftermarket-support-note")).toHaveCount(0);
  await expect(page.locator('[data-desk-expected-source-axis="N"]')).toBeVisible();
  expect(fixture.executeCalls).toBe(0);
});

test("N18 A1F daily/minute/today의 rows·axis_empty·expired와 지원 안내를 분리", async ({ page, isMobile }) => {
  const fixture = await installN18AftermarketFixture(page);
  await openDesk(page, Boolean(isMobile));
  await expect(page.locator("[data-desk-chart-count]")).toHaveAttribute("data-desk-chart-count", "2");
  await expect(page.getByTestId("aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);

  fixture.seriesMode = "axis_empty";
  await selectAxis(page, Boolean(isMobile), "정규장");
  await expect(page.locator("[data-desk-chart-count]")).toHaveAttribute("data-desk-chart-count", "0");
  await expect(page.locator("[data-desk-chart-empty]")).toContainText("선택 축에 저장된 봉이 없습니다");
  await expect(page.getByTestId("aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);

  fixture.seriesMode = "rows";
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(page.locator("[data-desk-chart-timeframe]")).toHaveAttribute("data-desk-chart-timeframe", "1m");
  await expect(page.locator("[data-desk-chart-count]")).toHaveAttribute("data-desk-chart-count", "2");

  fixture.seriesMode = "expired";
  await selectAxis(page, Boolean(isMobile), "통합");
  await expect(page.locator("[data-desk-current-bar-state]")).toHaveAttribute("data-desk-current-bar-state", "missing_retryable");
  await expect(page.locator("[data-desk-chart-count]")).toHaveAttribute("data-desk-chart-count", "2");
  await expect(page.getByTestId("aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);

  await page.getByRole("button", { name: isMobile ? "3분봉" : "당일 3분봉", exact: true }).click();
  await expect(page.getByTestId("today-coverage-info")).toContainText("부분 기준");
  await expect(page.getByTestId("today-volume").first()).toBeVisible();
  await expect(page.getByTestId("aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);
  expect(fixture.executeCalls).toBe(0);
});

test("N18 A1F A0 경계·4사 제출 차단과 기존 취소 조작 유지", async ({ page, isMobile }) => {
  const fixture = await installN18AftermarketFixture(page);
  await page.clock.install({ time: new Date("2026-09-14T09:00:00Z") });
  await openDesk(page, Boolean(isMobile));
  if (isMobile) {
    await page.getByTestId("desk-mobile-cta").getByRole("button", { name: "매수", exact: true }).click();
    await expect(page.getByRole("dialog", { name: "주문 티켓", exact: true })).toBeVisible();
  }

  for (const provider of ["kis", "kiwoom", "ls", "toss"]) {
    await switchProvider(page, fixture, provider);
    await expect(page.getByTestId("desk-submit-reason")).toHaveText(N18_A0_REASON);
    await expect(page.getByRole("button", { name: "주문 전송", exact: true })).toBeDisabled();
    await expect(page.getByTestId("order-aftermarket-support-note")).toHaveText(N18_AFTERMARKET_WARNING);
  }
  expect(fixture.executeCalls).toBe(0);

  const boundary = await page.evaluate(async () => {
    const times = [
      "2026-09-11T18:00:00+09:00",
      "2026-09-14T15:59:59+09:00",
      "2026-09-14T16:00:00+09:00",
      "2026-09-14T18:00:00+09:00",
      "2026-09-14T19:59:59+09:00",
      "2026-09-14T20:00:00+09:00",
    ];
    return Promise.all(times.map(async (at) => (await fetch(`/api/n18/guard-preview?at=${encodeURIComponent(at)}`)).json()));
  });
  expect(boundary.map((entry) => entry.a0_blocked)).toEqual([false, false, true, true, true, false]);
  expect(boundary.every((entry) => entry.sent === false)).toBe(true);

  if (isMobile) {
    await page.getByRole("dialog", { name: "주문 티켓", exact: true }).getByRole("button", { name: "주문 티켓 닫기", exact: true }).click();
    await page.getByRole("button", { name: "주문", exact: true }).click();
  }
  const cancelButton = page.getByRole("button", { name: "취소", exact: true }).first();
  await expect(cancelButton).toBeVisible();
  await expect(cancelButton).toBeEnabled();
  expect(fixture.cancelCalls).toBe(0);

  fixture.supportMode = "calendar_unverified";
  await switchProvider(page, fixture, "kis");
  if (isMobile) {
    await page.getByTestId("desk-mobile-cta").getByRole("button", { name: "매수", exact: true }).click();
  }
  await expect(page.getByTestId("desk-submit-reason")).toContainText("거래일·세션 권위를 확인할 수 없어");
  expect(fixture.executeCalls).toBe(0);
});

test("N18 A1F 금리 TR 필수 DATA_GB·paper preflight와 유효 prod query", async ({ page }) => {
  const fixture = await installN18AftermarketFixture(page);
  await openDesk(page, false);
  const outcomes = await page.evaluate(async () => {
    const invoke = async (query: string) => {
      const response = await fetch(`/api/domestic-stock/quote/comp-interest?FID_COND_MRKT_DIV_CODE=B&FID_COND_SCR_DIV_CODE=20403&FID_DIV_CLS_CODE=1&FID_DIV_CLS_CODE1=0${query}`);
      return { status: response.status, body: await response.json() };
    };
    return [
      await invoke(""),
      await invoke("&DATA_GB=4"),
      await invoke("&DATA_GB=2&mode=vps"),
      await invoke("&DATA_GB=2"),
    ];
  });
  expect(outcomes.slice(0, 3).map((entry) => entry.status)).toEqual([400, 400, 400]);
  expect(outcomes[0].body.message).toContain("DATA_GB is required");
  expect(outcomes[1].body.message).toContain("DATA_GB must be one of");
  expect(outcomes[2].body.message).toContain("unavailable in paper mode");
  expect(outcomes[3]).toMatchObject({ status: 200, body: { rt_cd: "0", tr_id: "HHPST070200C0", query: { DATA_GB: "2" } } });
  expect(fixture.compInterestBrokerCalls).toBe(1);
  expect(fixture.compInterestQueries).toHaveLength(4);
  expect(fixture.executeCalls).toBe(0);
});
