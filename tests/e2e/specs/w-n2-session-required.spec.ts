import { mkdirSync } from "node:fs";
import path from "node:path";
import type { Page } from "@playwright/test";

import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const dryUrl = `${gateway}/trading/watch-bot`;
const artifactDir = process.env.N13_ARTIFACT_DIR ?? "/tmp/n13-step1-artifacts";

function performance() {
  return {
    initial_capital: 100_000_000,
    current_equity: 100_000_000,
    cash_balance: 100_000_000,
    position_value: 0,
    realized_pnl: 0,
    unrealized_pnl: 0,
    total_pnl: 0,
    total_return_pct: 0,
    max_drawdown_pct: 0,
    closed_trades: 0,
    winning_trades: 0,
    losing_trades: 0,
    win_rate_pct: 0,
    day_start_equity: 100_000_000,
    peak_equity: 100_000_000,
  };
}

function account() {
  return {
    source: "w-n2-fixture",
    basis: "evaluation",
    deposit: 100_000_000,
    purchase_amount: 0,
    eval_amount: 0,
    total_eval: 100_000_000,
    available_cash: 100_000_000,
    total_equity: 100_000_000,
    updated_at: "2026-09-20T00:00:00Z",
  };
}

function legacyConfig() {
  return {
    id: "legacy-n2",
    name: "세션 수정 필요 잡",
    strategy_id: "bar-close",
    strategy_name: "봉 마감 전략",
    strategy_kind: "builder",
    params: {},
    stocks: [{ code: "005930", name: "삼성전자", exchange: "kospi" }],
    interval_seconds: 60,
    quantity_per_trade: 1,
    signal_timeframe: "1d",
    position_limit_basis: "evaluation",
    paper_starting_cash: 100_000_000,
    dry_run: true,
    auto_sell: false,
    enabled: false,
    cooldown_seconds: 0,
    allow_overnight: true,
    execution_provider: "kis",
    execution_profile: "paper",
    market_session: "legacy-unknown",
    created_at: "2026-09-20T00:00:00Z",
    updated_at: "2026-09-20T00:00:00Z",
  };
}

async function installFixtures(page: Page) {
  let mutationRequests = 0;
  const perf = performance();
  const config = legacyConfig();
  const summary = {
    currency: "KRW",
    money_scale: 1,
    ...config,
    stock_count: 1,
    stock_limit_amount_count: 0,
    stock_limit_ratio_count: 0,
    stock_limit_ratio_enabled: false,
    status: "stopped",
    total_cycles: 0,
    total_orders: 0,
    total_failures: 0,
    account: account(),
    performance: perf,
  };
  const detail = {
    currency: "KRW",
    money_scale: 1,
    config,
    runtime: {
      status: "stopped",
      total_cycles: 0,
      total_orders: 0,
      total_failures: 0,
    },
    account: account(),
    performance: perf,
    equity_curve: [],
    symbol_curves: {},
    benchmark_curves: {},
    fills: [],
    stocks: [],
    events: [],
  };

  await page.route("**/api/strategies", async (route) => {
    await route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({
        strategies: [{
          id: "bar-close",
          name: "봉 마감 전략",
          description: "W-N2 격리 fixture",
          category: "custom",
          params: [],
          graph_summary: { entry_trigger: "bar_close", entry_triggers: ["bar_close"] },
        }],
      }),
    });
  });
  await page.route("**/api/files/templates/bar-close", route => route.fulfill({ contentType: "application/json", body: JSON.stringify({ success: true, data: { id: "bar-close", name: "봉 마감 전략", yaml: "version: \"1.2\"\nmetadata:\n  name: 봉 마감 전략\nstrategy:\n  id: bar-close\n  indicators: []\n  entry:\n    logic: AND\n    conditions: []\n  exit:\n    logic: AND\n    conditions: []\n  risk: {}\n" } }) }));
  await page.route("**/api/execution/providers", async (route) => {
    await route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({
        providers: [{ provider: "kis", label: "한국투자증권", profiles: ["paper"], fill_kind: "native" }],
        default_provider: "kis",
        default_profile: "paper",
      }),
    });
  });
  await page.route("**/api/symbols/universe", async (route) => {
    await route.fulfill({ contentType: "application/json", body: JSON.stringify({ items: [] }) });
  });
  await page.route("**/api/symbols/search?*", async (route) => {
    await route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({
        query: "005930",
        total: 1,
        items: [{ code: "005930", name: "삼성전자", exchange: "kospi", exchange_name: "KOSPI" }],
      }),
    });
  });
  await page.route("**/api/auto-trading/dry-run/dashboard?*", async (route) => {
    await route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({
        status: "success",
        data: {
          user_id: "w-n2",
          mode: "paper",
          workspace_kind: "dry-run",
          currency: "KRW",
          money_scale: 1,
          kill_switch: false,
          settings: {
            paper_starting_cash: 100_000_000,
            commission_rate_pct: 0,
            tax_rate_pct: 0,
            slippage_rate_pct: 0,
          },
          account: account(),
          account_sources: [],
          portfolio_positions: [],
          performance: perf,
          jobs: [summary],
          stocks: [],
          equity_tail: [],
        },
      }),
    });
  });
  await page.route("**/api/auto-trading/dry-run/jobs/legacy-n2?*", async (route) => {
    if (route.request().method() !== "GET") mutationRequests += 1;
    await route.fulfill({
      status: route.request().method() === "GET" ? 200 : 422,
      contentType: "application/json",
      body: JSON.stringify(
        route.request().method() === "GET"
          ? { status: "success", data: detail }
          : { status: "failed", message: "market_session 수정 필요" },
      ),
    });
  });
  await page.route("**/api/auto-trading/dry-run/jobs", async (route) => {
    mutationRequests += 1;
    await route.fulfill({ status: 422, contentType: "application/json", body: JSON.stringify({ status: "failed" }) });
  });
  await page.route("**/api/auto-trading/dry-run/jobs/legacy-n2/{start,run}", async (route) => {
    mutationRequests += 1;
    await route.fulfill({ status: 422, contentType: "application/json", body: JSON.stringify({ status: "failed" }) });
  });

  return { mutationRequests: () => mutationRequests };
}

test("W-N2 생성·수정·시작은 세션 미선택/미상 값을 차단한다", async ({ page, isMobile }, testInfo) => {
  if (isMobile) await page.setViewportSize({ width: 390, height: 844 });
  const fixture = await installFixtures(page);
  await page.goto(dryUrl, { waitUntil: "networkidle" });

  const legacyRow = page
    .getByRole("link", { name: "세션 수정 필요 잡", exact: true })
    .locator("xpath=ancestor::tr");
  await expect(legacyRow.getByText(/수정 필요 · 저장된 대상 세션/)).toBeVisible();
  await expect(legacyRow.getByRole("button", { name: "세션 수정 필요 잡 시작" })).toBeDisabled();

  await page.getByRole("button", { name: "새 작업", exact: true }).click();
  const createDialog = page.getByRole("dialog", { name: "새 워치봇 작업 · 모의 · 6단계 설정" });
  await createDialog.getByLabel("작업 이름").fill("세션 필수 생성 검증");
  await createDialog.locator("select").first().selectOption("bar-close");
  await createDialog.getByRole("button", { name: "2. 감시 종목", exact: true }).click();
  await createDialog.getByPlaceholder("종목명·코드 검색").fill("005930");
  await createDialog.getByRole("button", { name: /삼성전자.*005930/ }).first().click();
  await expect(createDialog.getByText("대상 세션 (필수)", { exact: true })).toBeVisible();
  await createDialog.getByRole("button", { name: "6. 검토·확인", exact: true }).click();
  await createDialog.getByRole("button", { name: "저장", exact: true }).click();
  await expect(createDialog.getByText(/대상 세션이 없어 실행할 수 없습니다/).first()).toBeVisible();
  expect(fixture.mutationRequests()).toBe(0);
  await createDialog.getByRole("button", { name: "취소", exact: true }).click();

  await legacyRow.getByRole("link", { name: "세션 수정 필요 잡", exact: true }).click();
  await expect(page.getByRole("button", { name: "시작", exact: true })).toBeDisabled();
  await expect(page.getByRole("button", { name: "즉시 실행", exact: true })).toBeDisabled();
  await page.getByRole("tab", { name: "설정", exact: true }).click();
  await page.getByRole("button", { name: "6. 검토·확인", exact: true }).click();
  await page.getByRole("button", { name: "저장", exact: true }).click();
  await expect(page.getByText(/선택한 대상 세션이 감시 종목 시장과 맞지 않습니다/).first()).toBeVisible();
  expect(fixture.mutationRequests()).toBe(0);

  const screenshotDir = path.join(artifactDir, "screenshots");
  mkdirSync(screenshotDir, { recursive: true });
  await page.screenshot({
    path: path.join(screenshotDir, `${testInfo.project.name}-w-n2-session-required.png`),
    fullPage: true,
  });
});
