import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import {
  admitWatchBotOwnership,
  deleteWatchBotJob,
  getPromotableDryJobs,
  getWatchBotDashboard,
  getWatchBotExecutionCapabilities,
  getWatchBotJob,
  getWatchBotStockDetail,
  promoteDryJobToLive,
  runWatchBotJobNow,
  setWatchBotKillSwitch,
  startWatchBotJob,
  upsertWatchBotJob,
} from "./watch-bot";
import type { UpsertWatchBotJobRequest } from "@/types/watch-bot";

interface CapturedRequest {
  url: URL;
  method: string;
  body: Record<string, unknown> | null;
}

const persisted = {
  config: {
    id: "job-1",
    name: "테스트 잡",
    created_at: "2026-08-11T00:00:00Z",
    updated_at: "2026-08-11T00:00:00Z",
    execution_provider: "kis",
    execution_profile: "paper",
    builder_state: null,
  },
};

function success(data: unknown): Response {
  return new Response(JSON.stringify({ status: "success", data }), {
    status: 200,
    headers: { "content-type": "application/json" },
  });
}

test("execution capability reads carry the selected provider/market and reject missing axes", async t => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  let lastUrl: URL | undefined;
  globalThis.fetch = async input => {
    lastUrl = new URL(String(input));
    return success({ slicing: true, cancel: false, venue_candidates: [] });
  };
  assert.deepEqual(await getWatchBotExecutionCapabilities("live-order", "ls", "us"),
    { slicing: true, cancel: false, venue_candidates: [] });
  assert.equal(lastUrl?.pathname, "/api/auto-trading/live-order/execution-capabilities");
  assert.equal(lastUrl?.searchParams.get("execution_provider"), "ls");
  assert.equal(lastUrl?.searchParams.get("market"), "us");
  globalThis.fetch = async () => success({ slicing: true, venue_candidates: [] });
  await assert.rejects(getWatchBotExecutionCapabilities("dry-run", "kis", "kr"), /주문 설정 조회 실패/);
});

test("D34: 승격 후보 실패·불완전 응답은 0건이 아니며 정상 빈 목록으로 재시도된다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  globalThis.fetch = async () => new Response(JSON.stringify({ status: "error", message: "upstream unavailable" }));
  await assert.rejects(getPromotableDryJobs("dry-run"));
  globalThis.fetch = async () => success({});
  await assert.rejects(getPromotableDryJobs("dry-run"));
  globalThis.fetch = async () => success({ jobs: [] });
  assert.deepEqual(await getPromotableDryJobs("dry-run"), []);
});

test("B3: saved job start/run-now preserve the backend period rejection without extra GET", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  const methods: string[] = [];
  const reason = "평균: 봉 부족(확보 240봉)";
  globalThis.fetch = async (_url, init) => {
    methods.push(init?.method ?? "GET");
    return new Response(JSON.stringify({ status: "error", message: reason }), { status: 200 });
  };
  for (const action of [startWatchBotJob, runWatchBotJobNow]) {
    await assert.rejects(action("dry-run", "saved-daily-241"), (error: Error) => error.message === reason);
  }
  assert.deepEqual(methods, ["POST", "POST"]);
});

test("watch-bot API는 kind로 prefix와 profile을 함께 고정한다", async (t) => {
  const originalFetch = globalThis.fetch;
  const captured: CapturedRequest[] = [];
  t.after(() => {
    globalThis.fetch = originalFetch;
  });
  globalThis.fetch = async (input, init) => {
    const url = new URL(String(input));
    const method = init?.method ?? "GET";
    const body =
      typeof init?.body === "string"
        ? (JSON.parse(init.body) as Record<string, unknown>)
        : null;
    captured.push({ url, method, body });
    if (url.pathname.endsWith("/dashboard")) {
      return success({
        jobs: [],
        stocks: [],
        kill_switch: false,
        performance: {},
        settings: {},
      });
    }
    if (url.pathname.endsWith("/kill-switch")) {
      return success({ kill_switch: Boolean(body?.enabled) });
    }
    if (url.pathname.includes("/stocks/")) {
      return success({ stock: {} });
    }
    if (method === "DELETE") return success({ job_id: "job-1" });
    return success(persisted);
  };

  await getWatchBotDashboard("dry-run");
  await getWatchBotJob("live-order", "job-1");
  await upsertWatchBotJob("dry-run", {
    id: "",
    name: "dry",
  } as UpsertWatchBotJobRequest);
  await startWatchBotJob("live-order", "job-1", true);
  await runWatchBotJobNow("dry-run", "job-1", false);
  await deleteWatchBotJob("live-order", "job-1");
  await getWatchBotStockDetail("dry-run", "job-1", "005930");
  await setWatchBotKillSwitch("live-order", true);

  assert.deepEqual(
    captured.map(({ url, method }) => [method, url.pathname]),
    [
      ["GET", "/api/auto-trading/dry-run/dashboard"],
      ["GET", "/api/auto-trading/live-order/jobs/job-1"],
      ["POST", "/api/auto-trading/dry-run/jobs"],
      ["POST", "/api/auto-trading/live-order/jobs/job-1/start"],
      ["POST", "/api/auto-trading/dry-run/jobs/job-1/run-now"],
      ["DELETE", "/api/auto-trading/live-order/jobs/job-1"],
      ["GET", "/api/auto-trading/dry-run/jobs/job-1/stocks/005930"],
      ["POST", "/api/auto-trading/live-order/kill-switch"],
    ],
  );
  assert.equal(captured[0].url.searchParams.get("execution_profile"), "paper");
  assert.equal(captured[1].url.searchParams.get("execution_profile"), "prod");
  assert.equal(captured[2].body?.execution_profile, "paper");
  assert.equal(captured[3].body?.execution_profile, "prod");
  assert.equal(captured[3].body?.live_confirmed, true);
  assert.equal(captured[4].body?.live_confirmed, false);
  assert.equal(captured[5].url.searchParams.get("execution_profile"), "prod");
  assert.equal(captured[6].url.searchParams.get("execution_profile"), "paper");
  assert.equal(captured[7].body?.execution_profile, "prod");
});

test("소유권 조정은 명시 scope 확인과 실행 선택을 함께 보낸다", async (t) => {
  const originalFetch = globalThis.fetch;
  const captured: CapturedRequest[] = [];
  t.after(() => {
    globalThis.fetch = originalFetch;
  });
  globalThis.fetch = async (input, init) => {
    captured.push({
      url: new URL(String(input)),
      method: init?.method ?? "GET",
      body: typeof init?.body === "string"
        ? (JSON.parse(init.body) as Record<string, unknown>)
        : null,
    });
    return success({});
  };

  await admitWatchBotOwnership(
    "job-owned",
    "005930",
    "owned",
    2,
    undefined,
    true,
    "kis",
    "prod",
  );
  const request = captured[0];
  assert.ok(request);
  assert.equal(request.url.pathname, "/api/auto-trading/live-order/jobs/job-owned/ownership/005930");
  assert.equal(request.body?.confirm_scope, true);
  assert.equal(request.body?.execution_provider, "kis");
  assert.equal(request.body?.execution_profile, "prod");
  assert.equal(request.body?.quantity, 2);
  assert.equal(request.body?.avg_entry_price, undefined);
});

test("dry→live 승격은 양쪽 kind를 명시하고 비활성 live payload만 만든다", async (t) => {
  const originalFetch = globalThis.fetch;
  const captured: CapturedRequest[] = [];
  t.after(() => {
    globalThis.fetch = originalFetch;
  });
  globalThis.fetch = async (input, init) => {
    const url = new URL(String(input));
    const method = init?.method ?? "GET";
    const body =
      typeof init?.body === "string"
        ? (JSON.parse(init.body) as Record<string, unknown>)
        : null;
    captured.push({ url, method, body });
    if (url.pathname.endsWith("/dashboard")) return success({ jobs: [] });
    return success(persisted);
  };

  await getPromotableDryJobs("dry-run");
  await promoteDryJobToLive("dry-run", "live-order", "job-1");
  assert.equal(captured[0].url.pathname, "/api/auto-trading/dry-run/dashboard");
  assert.equal(captured[0].url.searchParams.get("execution_profile"), "paper");
  assert.equal(
    captured[1].url.pathname,
    "/api/auto-trading/dry-run/jobs/job-1",
  );
  assert.equal(captured[1].url.searchParams.get("execution_profile"), "paper");
  assert.equal(captured[2].url.pathname, "/api/auto-trading/live-order/jobs");
  assert.equal(captured[2].body?.execution_profile, "prod");
  assert.equal(captured[2].body?.dry_run, false);
  assert.equal(captured[2].body?.enabled, false);
  assert.equal(captured[2].body?.live_confirmed, false);

  const beforeInvalid = captured.length;
  await assert.rejects(
    () => promoteDryJobToLive("live-order", "dry-run", "job-1"),
    /모의 작업에서 실전 작업으로만/,
  );
  assert.equal(captured.length, beforeInvalid);
});

test("USD 고정소수 원장은 API 경계에서만 표시 달러로 환산한다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => {
    globalThis.fetch = originalFetch;
  });
  globalThis.fetch = async () =>
    success({
      currency: "USD",
      money_scale: 10_000,
      config: { id: "us-1", paper_starting_cash: 25_000 },
      runtime: {},
      account: {
        source: "virtual",
        basis: "evaluation",
        deposit: 1_000_000,
        purchase_amount: 250_000,
        eval_amount: 300_000,
        total_eval: 1_300_000,
        available_cash: 1_000_000,
        total_equity: 1_300_000,
      },
      performance: {
        initial_capital: 1_250_000,
        current_equity: 1_300_000,
        cash_balance: 1_000_000,
        position_value: 300_000,
        realized_pnl: -5_000,
        unrealized_pnl: 55_000,
        total_pnl: 50_000,
        closed_trades: 1,
        winning_trades: 0,
        losing_trades: 1,
      },
      equity_curve: [
        {
          timestamp: "2026-08-24T00:00:00Z",
          equity: 1_300_000,
          cash: 1_000_000,
          position_value: 300_000,
          realized_pnl: -5_000,
          unrealized_pnl: 55_000,
          total_pnl: 50_000,
          return_pct: 4,
          drawdown_pct: 0,
        },
      ],
      symbol_curves: { AAPL: { "2026-08-24T00:00:00Z": 1_300_000 } },
      benchmark_curves: { NASDAQ: { "2026-08-24T00:00:00Z": 19_000.25 } },
      fills: [
        {
          id: "fill-1",
          timestamp: "2026-08-24T00:00:00Z",
          stock_code: "AAPL",
          stock_name: "Apple",
          side: "BUY",
          quantity: 2,
          price: 1_234_567,
          amount: 2_469_134,
          realized_pnl: -1_234,
          dry_run: true,
        },
      ],
      stocks: [
        {
          code: "AAPL",
          name: "Apple",
          last_price: 123.4567,
          strategy_qty: 2,
          strategy_cost_amount: 2_469_134,
          strategy_market_value: 2_500_000,
          strategy_realized_pnl: -1_234,
          strategy_unrealized_pnl: 30_866,
          curve_base_price: 1_234_567,
          strategy_closed_trades: 0,
          strategy_winning_trades: 0,
          strategy_losing_trades: 0,
          trailing_active: false,
        },
      ],
      events: [],
    });

  const job = await getWatchBotJob("dry-run", "us-1");
  assert.equal(job.account.total_equity, 130);
  assert.equal(job.performance.total_pnl, 5);
  assert.equal(job.fills[0].price, 123.4567);
  assert.equal(job.stocks[0].last_price, 123.4567, "표시가는 이중 환산하지 않는다");
  assert.equal(job.stocks[0].strategy_market_value, 250);
  assert.equal(job.symbol_curves.AAPL["2026-08-24T00:00:00Z"], 130);
  assert.equal(
    job.benchmark_curves.NASDAQ["2026-08-24T00:00:00Z"],
    19_000.25,
    "벤치마크 표시는 고정소수 원장이 아니다",
  );
  assert.equal(job.config.paper_starting_cash, 25_000, "설정 금액은 표시 단위를 유지한다");
});


test("보호 재기준은 작업·종목 경로와 사유만 전송하고 거부 사유를 보존한다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  const { rebaseWatchBotProtection } = await import("./watch-bot");
  globalThis.fetch = async (input, init) => {
    assert.equal(new URL(String(input)).pathname, "/api/auto-trading/live-order/jobs/job-1/protect-rebase/005930");
    assert.equal(init?.method, "POST");
    assert.deepEqual(JSON.parse(String(init?.body)), { reason: "공급원 복원 불가" });
    return new Response(JSON.stringify({status:"error",message:"재기준할 확보된 완성봉이 없습니다"}), {status:200});
  };
  await assert.rejects(rebaseWatchBotProtection("live-order", "job-1", "005930", "공급원 복원 불가"), /재기준할 확보된 완성봉이 없습니다/);
});

test("P4-F1: nullable 계좌 6필드는 상세·목록·집계·출처별 snapshot에서 보존된다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  const { getWatchBotJob, listWatchBotJobs, getWatchBotDashboard } = await import("./watch-bot");
  const fields = ["deposit", "purchase_amount", "eval_amount", "total_eval", "available_cash", "total_equity"] as const;
  for (const value of [null, 0, 1230000]) {
    const account = { ...Object.fromEntries(fields.map((key) => [key, value])), source: value === null ? "unavailable" : "gateway", note: value === null ? "계좌 미확인" : null, updated_at: "2026-10-20T10:00:00Z" };
    const job = { id: "fixture", money_scale: 10000, currency: "USD", account, stocks: [], fills: [] };
    globalThis.fetch = async (input) => {
      const path = new URL(String(input)).pathname;
      const data = path.endsWith("/jobs/fixture") ? job : path.endsWith("/jobs") ? { jobs: [job] }
        : { money_scale: 10000, account, account_sources: [{ money_scale: 10000, snapshot: account }], jobs: [job], stocks: [] };
      return new Response(JSON.stringify({ status: "success", data }));
    };
    const detail = await getWatchBotJob("dry-run", "fixture");
    const jobs = await listWatchBotJobs("dry-run");
    const dashboard = await getWatchBotDashboard("dry-run");
    for (const actual of [detail.account, jobs[0].account, dashboard.account, dashboard.account_sources![0].snapshot]) {
      for (const key of fields) assert.equal(actual[key], value === null ? null : value / 10000, key);
      assert.equal(actual.updated_at, account.updated_at);
      assert.equal(actual.source, account.source);
      assert.equal(actual.note, account.note);
    }
  }
});
