import { expect, test, type Page, type Route } from "../support/authenticated";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";
const agentsUrl = `${gateway}/trading/markets/agents`;

const meta = {
  providers: [
    {
      label: "Codex Test Provider",
      provider: "openai",
      backend_url: "https://test.invalid/v1",
      env_var: "OPENAI_API_KEY",
      models: {
        quick: [{ label: "Quick Dynamic", value: "quick-dynamic" }],
        deep: [{ label: "Deep Dynamic", value: "deep-dynamic" }],
      },
    },
  ],
  analysts: [
    { label: "시장 분석가", value: "market" },
    { label: "뉴스 분석가", value: "news" },
  ],
  market_profiles: [
    { label: "자동", value: "auto" },
    { label: "국장", value: "kr" },
  ],
  research_depth_options: [
    { label: "얕게", value: 1, description: "빠른 조사" },
    { label: "보통", value: 3, description: "균형 조사" },
  ],
  output_languages: ["Korean", "__custom__"],
  defaults: {
    analysis_date: "2026-08-11",
    research_depth: 3,
    output_language: "Korean",
    market_profile: "auto",
    checkpoint_enabled: false,
  },
  env_status: { OPENAI_API_KEY: true },
  queue_length: 0,
};

const completedRunSummary = {
  run_id: "codex-run-completed",
  status: "completed",
  created_at: "2026-08-11T09:00:00",
  started_at: "2026-08-11T09:00:01",
  completed_at: "2026-08-11T09:01:00",
  ticker: "005930.KS",
  analysis_date: "2026-08-11",
  selected_analysts: ["market", "news"],
  agent_status: { "시장 분석가": "completed", "뉴스 분석가": "completed" },
  stats: { llm_calls: 2, tool_calls: 1, tokens_in: 100, tokens_out: 40 },
  queue_position: null,
};

const completedRun = {
  ...completedRunSummary,
  signal: "BUY",
  request: {
    analysis_date: "2026-08-11",
    llm_provider: "openai",
    quick_model: "quick-dynamic",
    deep_model: "deep-dynamic",
  },
  report_file: "/tmp/report.md",
  report_docx_file: "/tmp/report.docx",
  structured_report_file: "/tmp/report.json",
  report_sections: {
    final_trade_decision: {
      title: "최종 매매 결정",
      markdown: "BUY decision",
      html: "<p>BUY decision</p>",
      docx_file: "/tmp/final.docx",
    },
  },
  individual_report_sections: {
    portfolio_manager: {
      title: "포트폴리오 매니저",
      markdown: "portfolio decision",
      html: "<p>portfolio decision</p>",
      docx_file: "/tmp/portfolio.docx",
    },
  },
};

async function mockAgentsApi(
  page: Page,
  mutationBodies?: Record<string, unknown>,
  readCounts?: Record<string, number>,
) {
  // 종목 확인(국장 코드 → 이름·시장) 고정값 — 실서버 마스터 상태와 무관하게 005930.KS 로 보낸다.
  await page.route("**/api/symbols/005930", (route: Route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", data: { code: "005930", name: "삼성전자", exchange: "kospi", exchange_name: "KOSPI" } }) }),
  );
  await page.route("**/api/trading-agents/**", async (route: Route) => {
    const request = route.request();
    if (!["GET", "HEAD"].includes(request.method())) {
      expect(request.headers()["x-wts-request"]).toBe("1");
      expect(request.headers().authorization).toBeUndefined();
    }
    const path = new URL(request.url()).pathname;
    if (path.endsWith("/health")) {
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "ok" }) });
    }
    if (path.endsWith("/meta")) {
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(meta) });
    }
    if (path.endsWith("/runs") && request.method() === "GET") {
      if (readCounts) readCounts.list = (readCounts.list ?? 0) + 1;
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify([completedRunSummary]) });
    }
    if (path.endsWith(`/runs/${completedRun.run_id}`) && request.method() === "GET") {
      if (readCounts) readCounts.detail = (readCounts.detail ?? 0) + 1;
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(completedRun) });
    }
    if (path.endsWith("/runs") && request.method() === "POST") {
      if (mutationBodies) mutationBodies.create = request.postDataJSON();
      return route.fulfill({ status: 202, contentType: "application/json", body: JSON.stringify({ run_id: "codex-created-run" }) });
    }
    if (path.endsWith("/watch-job") && request.method() === "POST") {
      if (mutationBodies) mutationBodies.watch = request.postDataJSON();
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", run_id: completedRun.run_id, results: [{ target: "dry", ok: true }] }) });
    }
    return route.fulfill({ status: 404, contentType: "application/json", body: JSON.stringify({ detail: "not mocked" }) });
  });
}

test.describe("정식 TradingAgents 실행 보드", () => {
  test.beforeEach(async ({ isMobile }) => {
    test.skip(Boolean(isMobile), "데스크톱 실행 보드 계약은 모바일 프로젝트에서 건너뛴다.");
  });

  test("서버 메타 옵션과 구간별 보고서·감시봇 패널을 노출한다", async ({ page }) => {
    const reads: Record<string, number> = {};
    await mockAgentsApi(page, undefined, reads);
    await page.goto(agentsUrl, { waitUntil: "networkidle" });

    await expect(page.locator(".ds-topbar-title")).toHaveText("AI 분석");
    await expect(page.getByTestId("tradingagents-run-form")).toContainText("Codex Test Provider");
    await expect(page.getByTestId("tradingagents-run-form")).toContainText("Quick Dynamic");
    await page.getByRole("row", { name: /005930/ }).first().click();
    await expect(page.getByText("최종 매매 결정", { exact: true })).toBeVisible();
    await expect(page.getByText("포트폴리오 매니저", { exact: true })).toBeVisible();
    await expect(page.getByTestId("tradingagents-watch-job-panel")).toContainText("워치봇 모의");
    expect(reads.list).toBe(1);
    expect(reads.detail).toBe(1);
  });

  test("확인 뒤 실행 생성과 dry 감시봇 payload를 게이트웨이 계약대로 보낸다", async ({ page }) => {
    test.skip(process.env.AGENTS_MUTATION_E2E !== "1", "API mock 쓰기 계약 검증에서만 실행한다.");
    const bodies: Record<string, unknown> = {};
    await mockAgentsApi(page, bodies);
    await page.goto(agentsUrl, { waitUntil: "networkidle" });
    await page.getByRole("row", { name: /005930/ }).first().click();
    // 대상 소멸: AUTH-04 removed OperatorAuthDialog; page.tsx now uses the shell session.
    await expect(page.getByRole("button", { name: "관리자 인증" })).toHaveCount(0);
    await page.getByPlaceholder(/종목코드 또는 미국 종목 기호/).first().fill("005930");

    page.once("dialog", (dialog) => dialog.accept());
    await page.getByRole("button", { name: "분석 시작" }).click();
    await expect.poll(() => bodies.create).toBeTruthy();
    expect(bodies.create).toMatchObject({
      ticker: "005930.KS",
      analysis_date: "2026-08-11",
      llm_provider: "openai",
      quick_model: "quick-dynamic",
      deep_model: "deep-dynamic",
    });

    // Creating a run selects its new ID. The fixture only has a completed report
    // for codex-run-completed; reselect that report before creating its watch job.
    await page.getByRole("row", { name: /005930/ }).first().click();
    page.once("dialog", (dialog) => dialog.accept());
    await page.getByRole("button", { name: "워치봇 작업 만들기" }).click();
    await expect.poll(() => bodies.watch).toBeTruthy();
    expect(bodies.watch).toEqual({
      targets: ["dry"],
      execution_provider: "kis",
      quantity_per_trade: 1,
      client_request_id: expect.stringMatching(/^[0-9a-f-]{36}$/),
    });
  });
});
