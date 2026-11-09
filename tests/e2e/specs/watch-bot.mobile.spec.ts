/**
 * 워치봇 모바일 안전 UX E2E 계약.
 *
 * 결론: P5 이후 모든 화면의 기준 탐색은 전역 레일이며, 모달 z-index 120이
 * 레일의 기본 stacking level보다 높아야 한다. 폐기된 `모바일 주요 탐색`
 * 전용 하단 내비 선택자는 현재 셸에 존재하지 않으므로 기각한다.
 */
import { expect, test, type Page } from "../support/authenticated";

test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";
const dryUrl = `${gateway}/trading/watch-bot`;

function performance() {
  return {
    initial_capital: 100_000_000,
    current_equity: 101_000_000,
    cash_balance: 90_000_000,
    position_value: 11_000_000,
    realized_pnl: 500_000,
    unrealized_pnl: 500_000,
    total_pnl: 1_000_000,
    total_return_pct: 1,
    max_drawdown_pct: 0.5,
    closed_trades: 2,
    winning_trades: 1,
    losing_trades: 1,
    win_rate_pct: 50,
    day_start_equity: 100_500_000,
    peak_equity: 101_500_000,
  };
}

function dashboard(killSwitch = false) {
  const perf = performance();
  return {
    status: "success",
    data: {
      user_id: "mobile-e2e",
      mode: "paper",
      workspace_kind: "dry-run",
      kill_switch: killSwitch,
      settings: {
        paper_starting_cash: 100_000_000,
        commission_rate_pct: 0.015,
        tax_rate_pct: 0.2,
        slippage_rate_pct: 0.02,
      },
      account: {
        source: "e2e",
        basis: "evaluation",
        deposit: 90_000_000,
        purchase_amount: 10_000_000,
        eval_amount: 11_000_000,
        total_eval: 101_000_000,
        available_cash: 90_000_000,
        total_equity: 101_000_000,
      },
      performance: perf,
      jobs: [{
        id: "mobile-e2e-job",
        name: "모바일 E2E 잡",
        strategy_id: "e2e",
        strategy_name: "E2E 전략",
        strategy_kind: "builder",
        enabled: false,
        dry_run: true,
        auto_sell: false,
        interval_seconds: 60,
        quantity_per_trade: 1,
        signal_timeframe: "D",
        position_limit_basis: "evaluation",
        stock_limit_amount_count: 0,
        stock_limit_ratio_count: 0,
        stock_limit_ratio_enabled: false,
        daily_loss_limit_pct: 10,
        status: "stopped",
        stock_count: 1,
        total_cycles: 2,
        total_orders: 0,
        total_failures: 0,
        allow_overnight: false,
        last_run_at: null,
        account: {},
        performance: perf,
      }],
      stocks: [{
        job_id: "mobile-e2e-job",
        job_name: "모바일 E2E 잡",
        code: "005930",
        name: "삼성전자",
        last_signal_action: "HOLD",
        last_signal_reason: "대기",
        last_price: 80_000,
        holding_qty: 0,
        strategy_qty: 0,
        strategy_unrealized_pnl: 0,
        last_order_status: "—",
      }],
      equity_tail: [
        { timestamp: "2026-08-15T00:00:00Z", equity: 100_000_000 },
        { timestamp: "2026-08-15T01:00:00Z", equity: 101_000_000 },
      ],
    },
  };
}

async function mockWorkspace(page: Page) {
  let killSwitch = false;
  await page.route("**/api/auto-trading/dry-run/dashboard?*", async (route) => {
    await route.fulfill({ contentType: "application/json", body: JSON.stringify(dashboard(killSwitch)) });
  });
  await page.route("**/api/auto-trading/dry-run/jobs/mobile-e2e-job?*", async (route) => {
    await route.fulfill({ contentType: "application/json", body: JSON.stringify({ status: "failed", message: "상세는 이 카드 테스트 범위 밖입니다" }) });
  });
  return {
    enableKillSwitch: () => { killSwitch = true; },
  };
}

test.describe("워치봇 모바일 조작 안전 UX", () => {
  test.beforeEach(async ({ isMobile }) => {
    test.skip(!isMobile, "모바일 워치봇 계약은 모바일 프로젝트에서만 검증한다.");
  });

  test("잡·종목을 가로 스크롤 없는 카드와 44px 조작 행으로 표시한다", async ({ page }) => {
    await mockWorkspace(page);
    await page.goto(dryUrl, { waitUntil: "networkidle" });
    await expect(page.locator(".ds-watchbot-job-card-table")).toBeVisible();
    await expect(page.locator(".ds-watchbot-stock-card-table")).toBeVisible();
    const start = page.getByRole("button", { name: "모바일 E2E 잡 시작" });
    const box = await start.boundingBox();
    expect(box?.width).toBeGreaterThanOrEqual(44);
    expect(box?.height).toBeGreaterThanOrEqual(44);
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1);

    await page.getByRole("button", { name: "새 작업", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "새 워치봇 작업 · 6단계 설정" });
    await expect(dialog).toBeVisible();
    const dialogLayer = dialog.locator("xpath=..");
    const rail = page.getByTestId("global-nav-rail");
    const dialogZIndex = Number(
      await dialogLayer.evaluate((element) => getComputedStyle(element).zIndex),
    );
    const railZIndex = await rail.evaluate(
      (element) => getComputedStyle(element).zIndex,
    );
    expect(dialogZIndex).toBeGreaterThan(
      railZIndex === "auto" ? 0 : Number(railZIndex),
    );
  });

  test("dry 시작은 인라인 재확인하고 킬스위치는 히스토리 확인 시트를 거친다", async ({ page }) => {
    test.skip(
      process.env.WATCHBOT_DRY_MUTATION_E2E !== "1",
      "명시적으로 요청한 dry 조작 검증에서만 실행한다.",
    );
    const workspace = await mockWorkspace(page);
    let startRequests = 0;
    let killRequests = 0;
    await page.route("**/api/auto-trading/dry-run/jobs/mobile-e2e-job/start", async (route) => {
      startRequests += 1;
      const body = route.request().postDataJSON();
      expect(body.execution_profile).toBe("paper");
      expect(body.live_confirmed).toBe(false);
      await route.fulfill({ contentType: "application/json", body: JSON.stringify({ status: "success", data: {} }) });
    });
    await page.route("**/api/auto-trading/dry-run/kill-switch", async (route) => {
      killRequests += 1;
      workspace.enableKillSwitch();
      await route.fulfill({ contentType: "application/json", body: JSON.stringify({ status: "success", data: {} }) });
    });

    await page.goto(dryUrl, { waitUntil: "networkidle" });
    const start = page.getByRole("button", { name: "모바일 E2E 잡 시작" });
    await start.click();
    const inline = page.getByRole("group", { name: "모바일 E2E 잡 모의 작업 확인" });
    await expect(inline).toContainText("작업을 시작할까요?");
    expect(startRequests).toBe(0);
    await inline.getByRole("button", { name: "취소", exact: true }).click();
    expect(startRequests).toBe(0);
    await start.click();
    await inline.getByRole("button", { name: "실행", exact: true }).click();
    await expect.poll(() => startRequests).toBe(1);

    const kill = page.getByRole("button", { name: "킬스위치 켜기", exact: true });
    await kill.click();
    const sheet = page.getByRole("dialog", { name: "킬스위치 확인" });
    await expect(sheet).toBeVisible();
    await page.goBack();
    await expect(sheet).toBeHidden();
    expect(killRequests).toBe(0);

    await kill.click();
    await sheet.getByRole("button", { name: "킬스위치 켜기", exact: true }).click();
    await expect.poll(() => killRequests).toBe(1);
  });
});

// The same live-order lock applies to desktop and mobile; all APIs stay local mocks.
test("실전 잠금 워치봇 안내와 시작 버튼", async ({ page }, info) => {
  const before = process.env.LIVE_ORDERS_SCREENSHOT_BEFORE === "1";
  const origin = new URL(gateway).origin;
  let writes = 0;
  await page.routeWebSocket("**/*", socket => socket.close());
  await page.route("**/api/**", route => {
    const request = route.request();
    expect(new URL(request.url()).origin).toBe(origin);
    if (request.method() !== "GET") writes += 1;
    const pathname = new URL(request.url()).pathname;
    if (pathname === "/api/execution/live-orders") return route.fulfill({ json: { enabled: false } });
    if (pathname.endsWith("/dashboard")) {
      const body = dashboard();
      Object.assign(body.data, { workspace_kind: "live-order", mode: "prod" });
      Object.assign(body.data.jobs[0], { name: "실전 잠금 확인", dry_run: false, market_session: "UN", currency: "KRW" });
      return route.fulfill({ json: body });
    }
    if (pathname.includes("stream")) return route.abort();
    return route.fulfill({ json: { status: "success", data: {}, items: [], providers: [] } });
  });
  await page.goto(`${gateway}/watch-live/watch-bot`, { waitUntil: "domcontentloaded" });
  const start = page.getByRole("button", { name: "실전 잠금 확인 시작", exact: true });
  const message = page.getByRole("status").filter({ hasText: "실전 주문이 꺼져 있습니다" });
  await page.getByLabel("실계좌 확인", { exact: true }).check();
  if (before) {
    await expect(start).toBeEnabled();
    await expect(message).toHaveCount(0);
  } else {
    await expect(message).toBeVisible();
    await expect(page.getByText("주문 실행: 차단 중", { exact: true })).toBeVisible();
    await expect(start).toBeDisabled();
    await expect(page.getByRole("button", { name: "실전 잠금 확인 즉시 실행", exact: true })).toBeDisabled();
    await message.scrollIntoViewIfNeeded();
    await page.screenshot({ path: info.outputPath("watch-live-lock-message.png") });
    await start.scrollIntoViewIfNeeded();
  }
  await page.screenshot({ path: info.outputPath(`watch-live-${before ? "before" : "after"}.png`), fullPage: true });
  expect(writes, "실전 시작·전송 0건").toBe(0);
});
