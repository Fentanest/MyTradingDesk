import assert from "node:assert/strict";
import test from "node:test";

import {
  ALPHA_QUOTA_TOOLTIP,
  cancelTradingAgentsRun,
  createTradingAgentsRun,
  createTradingAgentsWatchJob,
  formatAlphaQuotaLabel,
  formatSecRecoveryStatus,
  requeueTradingAgentsRun,
} from "./trading-agents";

test("TradingAgents mutation은 메모리 operator bearer를 헤더로만 보낸다", async (t) => {
  const originalFetch = globalThis.fetch;
  const captured: Array<{ url: URL; headers: Headers }> = [];
  t.after(() => { globalThis.fetch = originalFetch; });
  globalThis.fetch = async (input, init) => {
    captured.push({ url: new URL(String(input)), headers: new Headers(init?.headers) });
    return new Response(JSON.stringify({ run_id: "run-1", results: [] }), {
      status: 200,
      headers: { "content-type": "application/json" },
    });
  };

  const token = "memory-only-token";
  await createTradingAgentsRun({
    ticker: "NVDA", analysis_date: "2026-09-03", analysts: ["market"], research_depth: 1,
    llm_provider: "deepseek", backend_url: null, quick_model: "quick", deep_model: "deep",
    market_profile: "us", output_language: "Korean", checkpoint_enabled: true, clear_checkpoints: false,
  }, token);
  await cancelTradingAgentsRun("run-1", token);
  await requeueTradingAgentsRun("run-1", token);
  await createTradingAgentsWatchJob("run-1", {
    targets: ["dry"], execution_provider: "ls", quantity_per_trade: 1,
  }, token);

  assert.equal(captured.length, 4);
  assert.ok(captured.every((item) => item.headers.get("authorization") === `Bearer ${token}`));
  assert.ok(captured.every((item) => !item.url.toString().includes(token)));
});

test("SEC recovery-required 구조 필드를 사용자 복구 대기 문구로 표시한다", () => {
  const rendered = formatSecRecoveryStatus(
    {
      status: "unavailable",
      recovery_required: true,
      ready_for_controlled_probe: true,
      next_eligible_at: "2026-08-28T01:11:11Z",
      last_status_code: 403,
      stale: true,
    },
    (value) => (value === "2026-08-28T01:11:11Z" ? "08-28 10:11" : "—"),
  );

  assert.equal(rendered, "복구 대기 · 다음 통제 08-28 10:11");
});

test("SEC recovery가 열렸으면 제공자 상태를 그대로 표시한다", () => {
  assert.equal(formatSecRecoveryStatus({ status: "available", recovery_required: false }), "available");
  assert.equal(formatSecRecoveryStatus(undefined), "—");
});

test("Alpha 카운터는 비권위 관측값과 소진 latch를 구분한다", () => {
  assert.equal(
    formatAlphaQuotaLabel({
      et_day_calls: 7,
      rolling_24h_calls: 9,
      rate_limit_detected_at: null,
      estimated_remaining: 16,
      authoritative: false,
    }),
    "Alpha 관측 잔여 16/25",
  );
  assert.equal(
    formatAlphaQuotaLabel({
      et_day_calls: 7,
      rolling_24h_calls: 9,
      rate_limit_detected_at: "2026-09-01T12:00:00Z",
      estimated_remaining: 0,
      authoritative: false,
    }),
    "Alpha 한도 응답 감지 · 잔여 0/25",
  );
  assert.equal(formatAlphaQuotaLabel(null), "Alpha 관측 잔여 —/25");
});

test("Alpha 툴팁은 리셋·롤링·외부 사용 한계를 모두 밝힌다", () => {
  assert.match(ALPHA_QUOTA_TOOLTIP, /공식 리셋 시각은 공개되지 않았습니다/);
  assert.match(ALPHA_QUOTA_TOOLTIP, /롤링 24시간은 커뮤니티 통설/);
  assert.match(ALPHA_QUOTA_TOOLTIP, /외부 사용은 관측할 수 없습니다/);
});
