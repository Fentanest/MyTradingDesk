import { expect, test } from "../support/authenticated";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";
const dryUrl = `${gateway}/trading/watch-bot`;
const liveUrl = `${gateway}/watch-live/watch-bot`;

test.describe("정식 워치봇 보드", () => {
  test.beforeEach(async ({ isMobile }) => {
    test.skip(Boolean(isMobile), "데스크톱 워치봇 계약은 모바일 프로젝트에서 건너뛴다.");
  });

  test("dry와 live가 서로 다른 GET prefix·profile을 읽고 live는 목업으로 강등하지 않는다", async ({
    page,
  }) => {
    const requests: string[] = [];
    page.on("request", (request) => {
      if (request.url().includes("/api/auto-trading/"))
        requests.push(request.url());
    });

    await page.goto(dryUrl, { waitUntil: "networkidle" });
    await expect(page.locator(".ds-topbar-title")).toHaveText("워치봇 모의");
    await expect(page.getByTestId("global-nav-content").getByText("모의", { exact: true })).toBeVisible();
    await expect(
      page.getByRole("status").filter({ hasText: /마지막 조회|조회 실패/ }),
    ).toBeVisible();

    const firstJob = page.locator('a[href*="/watch-bot/jobs/"]').first();
    if ((await firstJob.count()) > 0) {
      await firstJob.click();
      for (const tab of ["개요", "종목", "성과 분석", "설정", "이벤트"]) {
        await page.getByRole("tab", { name: tab, exact: true }).click();
        await expect(
          page.getByRole("tab", { name: tab, exact: true }),
        ).toHaveAttribute("aria-selected", "true");
      }
    }

    await page.goto(liveUrl, { waitUntil: "networkidle" });
    await expect(page.locator(".ds-topbar-title")).toHaveText("워치봇 실전");
    await expect(page.getByTestId("global-nav-content").getByText("실전", { exact: true })).toBeVisible();
    await expect(
      page.getByText("실계좌 자동매매", { exact: true }),
    ).toBeVisible();
    await expect(page.getByText(/샘플 데이터|목업 데이터/)).toHaveCount(0);

    expect(
      requests.some(
        (url) =>
          url.includes("/dry-run/dashboard") &&
          url.includes("execution_profile=paper"),
      ),
    ).toBeTruthy();
    expect(
      requests.some(
        (url) =>
          url.includes("/live-order/dashboard") &&
          url.includes("execution_profile=prod"),
      ),
    ).toBeTruthy();
  });

  test("리스크 패널은 서킷 여유를 표시하고 새 트립만 브라우저 알림으로 보낸다", async ({
    page,
  }) => {
    await page.addInitScript(() => {
      const target = window as Window & {
        __watchBotNotifications: Array<{ title: string; body: string }>;
      };
      target.__watchBotNotifications = [];
      class FakeNotification {
        static permission = "default";
        static async requestPermission() {
          FakeNotification.permission = "granted";
          return "granted";
        }
        constructor(title: string, options?: NotificationOptions) {
          target.__watchBotNotifications.push({
            title,
            body: options?.body ?? "",
          });
        }
      }
      Object.defineProperty(window, "Notification", {
        configurable: true,
        value: FakeNotification,
      });
    });

    let dashboardCalls = 0;
    await page.route("**/api/auto-trading/dry-run/dashboard?*", async (route) => {
      dashboardCalls += 1;
      const currentEquity = dashboardCalls === 1 ? 92 : 88;
      const performance = {
        initial_capital: 100,
        current_equity: currentEquity,
        cash_balance: currentEquity,
        position_value: 0,
        realized_pnl: currentEquity - 100,
        unrealized_pnl: 0,
        total_pnl: currentEquity - 100,
        total_return_pct: currentEquity - 100,
        max_drawdown_pct: 100 - currentEquity,
        closed_trades: 0,
        winning_trades: 0,
        losing_trades: 0,
        win_rate_pct: 0,
        day_start_equity: 100,
        peak_equity: 100,
      };
      await route.fulfill({
        contentType: "application/json",
        body: JSON.stringify({
          status: "success",
          data: {
            user_id: "risk-e2e",
            mode: "paper",
            workspace_kind: "dry-run",
            kill_switch: false,
            settings: {
              paper_starting_cash: 100,
              commission_rate_pct: 0,
              tax_rate_pct: 0,
              slippage_rate_pct: 0,
            },
            account: {
              source: "e2e",
              basis: "evaluation",
              deposit: currentEquity,
              purchase_amount: 0,
              eval_amount: 0,
              total_eval: currentEquity,
              available_cash: currentEquity,
              total_equity: currentEquity,
            },
            performance,
            jobs: [
              {
                id: "risk-e2e-job",
                name: "리스크 E2E 작업",
                strategy_id: "e2e",
                strategy_name: "E2E 전략",
                strategy_kind: "builder",
                enabled: true,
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
                status: "running",
                stock_count: 0,
                total_cycles: 1,
                total_orders: 0,
                total_failures: 0,
                allow_overnight: false,
                account: {},
                performance,
              },
            ],
            stocks: [],
          },
        }),
      });
    });

    await page.goto(dryUrl, { waitUntil: "networkidle" });
    await expect(page.getByText("작업별 위험 한도", { exact: true })).toBeVisible();
    await expect(page.getByText("주의 1건", { exact: true })).toBeVisible();
    await page
      .getByRole("button", { name: "데스크톱 알림 켜기", exact: true })
      .click();
    await expect(page.getByText("데스크톱 알림 켜짐", { exact: true })).toBeVisible();

    await page.getByRole("button", { name: "새로고침", exact: true }).click();
    await expect(page.getByText("위험 한도 초과 1건", { exact: true })).toBeVisible();
    await expect
      .poll(() =>
        page.evaluate(
          () =>
            (
              window as Window & {
                __watchBotNotifications: Array<{ title: string }>;
              }
            ).__watchBotNotifications.length,
        ),
      )
      .toBe(1);
    expect(
      await page.evaluate(
        () =>
          (
            window as Window & {
              __watchBotNotifications: Array<{ title: string }>;
            }
          ).__watchBotNotifications[0]?.title,
      ),
    ).toContain("위험 한도 초과");
  });

  test("dry 잡 생성→시작→실행→5탭·종목→편집→정지→삭제와 킬스위치를 복구한다", async ({
    page,
  }) => {
    test.skip(
      process.env.WATCHBOT_DRY_MUTATION_E2E !== "1",
      "명시적으로 요청한 dry 조작 검증에서만 실행한다.",
    );
    const suffix = Date.now().toString(36);
    const jobName = `Codex E2E ${suffix}`;
    const editedName = `${jobName} 편집`;

    await page.goto(dryUrl, { waitUntil: "networkidle" });
    const killWasEnabled =
      (
        await page
          .getByRole("button", { name: /킬스위치 (켜기|해제)/ })
          .textContent()
      )?.includes("해제") ?? false;

    await page.getByRole("button", { name: "새 작업", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "새 워치봇 작업 · 모의 · 6단계 설정" });
    await expect(dialog).toBeVisible();

    await dialog
      .getByRole("button", { name: "6. 검토·확인", exact: true })
      .click();
    await dialog.getByRole("button", { name: "저장", exact: true }).click();
    await expect(
      dialog.getByText("작업 이름을 입력해주세요.", { exact: true }),
    ).toBeVisible();

    await dialog.getByRole("button", { name: "1. 전략", exact: true }).click();
    await dialog.getByLabel("작업 이름").fill(jobName);
    const strategy = dialog.locator("select").first();
    await expect(strategy.locator("option")).not.toHaveCount(1);
    const strategyValue = await strategy
      .locator("option")
      .nth(1)
      .getAttribute("value");
    expect(strategyValue).toBeTruthy();
    await strategy.selectOption(strategyValue!);

    await dialog
      .getByRole("button", { name: "2. 감시 종목", exact: true })
      .click();
    await dialog.getByPlaceholder("종목명·코드 검색").fill("005930");
    const symbolResult = dialog
      .getByRole("button", { name: /삼성전자.*005930/ })
      .first();
    await expect(symbolResult).toBeVisible();
    await symbolResult.click();
    // Explicit saved session is required since W-N2; dry jobs use the same form.
    await dialog.locator("select").filter({ has: page.locator('option[value="J"]') }).selectOption("J");

    await dialog
      .getByRole("button", { name: "6. 검토·확인", exact: true })
      .click();
    await expect(dialog.getByText("1개", { exact: true })).toBeVisible();
    await dialog.getByRole("button", { name: "저장", exact: true }).click();
    await expect(dialog).toBeHidden();

    let row = page
      .getByRole("link", { name: jobName, exact: true })
      .locator("xpath=ancestor::tr");
    await expect(row).toBeVisible();
    await row.getByTitle("시작").click();
    await expect(row).toContainText("실행 중");
    await row.getByTitle("즉시 실행").click();

    await row.locator('a[href*="/watch-bot/jobs/"]').first().click();
    for (const tab of ["개요", "종목", "성과 분석", "설정", "이벤트"]) {
      await page.getByRole("tab", { name: tab, exact: true }).click();
      await expect(
        page.getByRole("tab", { name: tab, exact: true }),
      ).toHaveAttribute("aria-selected", "true");
    }

    await page.getByRole("tab", { name: "종목", exact: true }).click();
    const stockLink = page.locator('a[href*="/stocks/"]').first();
    await expect(stockLink).toBeVisible();
    await stockLink.click();
    await expect(
      page.getByRole("button", { name: "일봉", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "NXT", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "통합", exact: true }),
    ).toBeVisible();

    await page.goto(
      `${dryUrl}/jobs/${encodeURIComponent(await page.url().split("/jobs/")[1].split("/stocks/")[0])}?tab=settings`,
      { waitUntil: "networkidle" },
    );
    await page.getByLabel("작업 이름").fill(editedName);
    await page
      .getByRole("button", { name: "6. 검토·확인", exact: true })
      .click();
    // Editing reloads the selected strategy asynchronously. Wait for its period contract.
    await expect(page.getByText("전략 기간을 확인하고 있습니다", { exact: false })).toHaveCount(0);
    await page.getByRole("button", { name: "저장", exact: true }).click();
    await expect(
      page.getByText(
        /저장 후 즉시 실행했습니다|작업을 저장했습니다|서버 설정이 변경되었습니다/,
      ).first(),
    ).toBeVisible();

    await page.goto(dryUrl, { waitUntil: "networkidle" });
    row = page
      .getByRole("link", { name: editedName, exact: true })
      .locator("xpath=ancestor::tr");
    await expect(row).toBeVisible();
    if ((await row.getByTitle("정지").count()) > 0) {
      await row.getByTitle("정지").click();
      await expect(row).not.toContainText("실행 중");
    }

    if (!killWasEnabled) {
      await page
        .getByRole("button", { name: "킬스위치 켜기", exact: true })
        .click();
      await page.getByRole("dialog", { name: "킬스위치 확인" }).getByRole("button", { name: "킬스위치 켜기", exact: true }).click();
      await expect(
        page.getByRole("button", { name: "킬스위치 해제", exact: true }),
      ).toBeVisible();
      await page
        .getByRole("button", { name: "킬스위치 해제", exact: true })
        .click();
      await page.getByRole("dialog", { name: "킬스위치 확인" }).getByRole("button", { name: "킬스위치 해제", exact: true }).click();
      await expect(
        page.getByRole("button", { name: "킬스위치 켜기", exact: true }),
      ).toBeVisible();
    }

    await row.getByTitle("삭제").click();
    await page.getByRole("dialog", { name: "워치봇 작업 삭제" }).getByRole("button", { name: "취소", exact: true }).click();
    await expect(row).toBeVisible();
    await row.getByTitle("삭제").click();
    await page.getByRole("dialog", { name: "워치봇 작업 삭제" }).getByRole("button", { name: "삭제", exact: true }).click();
    await expect(
      page.getByRole("link", { name: editedName, exact: true }),
    ).toHaveCount(0);
  });
});
