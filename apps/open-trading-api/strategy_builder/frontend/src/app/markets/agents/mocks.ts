/**
 * TradingAgents 조회 보드 — 연결 실패를 명시하기 위한 목업 런/조회 데이터.
 *
 * - MOCK_RUNS / MOCK_LOOKUP_ITEMS: 게이트웨이(2997)나 업스트림(2999)이 죽어 있을 때
 *   화면이 크래시 없이 전체 구성을 보여주기 위한 인라인 샘플. 필드 구성은
 *   `GET /agents/api/runs` 실측 응답(2026-08 기준)을 그대로 따른다.
 * 실행 폼 옵션은 정적 사본을 두지 않고 게이트웨이 `/api/trading-agents/meta`에서
 * 동적으로 읽는다. 목업 모드에서는 모든 쓰기를 잠가 샘플을 실데이터로 오인하지 않는다.
 */

import type {
  TradingAgentsReportItem,
  TradingAgentsRun,
} from "@/lib/api/trading-agents";

/* ── 에이전트 팀 구성(2999 agent_status 실측 키 기준) ─────────────────── */

export const AGENT_TEAMS: { team: string; agents: string[] }[] = [
  { team: "애널리스트 팀", agents: ["시장 분석가", "심리 분석가", "뉴스 분석가", "펀더멘털 분석가"] },
  { team: "리서치 팀", agents: ["강세 리서처", "약세 리서처", "리서치 매니저"] },
  { team: "트레이딩 팀", agents: ["트레이더"] },
  { team: "리스크 관리 팀", agents: ["공격적 분석가", "중립 분석가", "보수적 분석가"] },
  { team: "포트폴리오 관리", agents: ["포트폴리오 매니저"] },
];

/* ── 목업 런 — 실측 스키마와 같은 필드 구성, 상태별 1건 이상 ──────────── */

const ALL_DONE: Record<string, string> = Object.fromEntries(
  AGENT_TEAMS.flatMap((t) => t.agents).map((a) => ["" + a, "completed"]),
);

export const MOCK_RUNS: TradingAgentsRun[] = [
  {
    run_id: "mock-a1b2c3d4",
    status: "running",
    created_at: "2026-08-02T09:05:11",
    started_at: "2026-08-02T09:05:12",
    completed_at: null,
    ticker: "005930.KS",
    asset_type: "stock",
    market_profile: "kr",
    selected_analysts: ["market", "social", "news", "fundamentals"],
    agent_status: {
      "시장 분석가": "completed",
      "심리 분석가": "completed",
      "뉴스 분석가": "in_progress",
      "펀더멘털 분석가": "pending",
      "강세 리서처": "pending",
      "약세 리서처": "pending",
      "리서치 매니저": "pending",
      "트레이더": "pending",
      "공격적 분석가": "pending",
      "중립 분석가": "pending",
      "보수적 분석가": "pending",
      "포트폴리오 매니저": "pending",
    },
    stats: { llm_calls: 9, tool_calls: 0, tokens_in: 182_340, tokens_out: 21_055 },
    signal: null,
    wall_time_summary: null,
    error: null,
    queue_position: null,
    request: {
      ticker: "005930.KS",
      analysis_date: "2026-08-02",
      analysts: ["market", "social", "news", "fundamentals"],
      research_depth: 3,
      llm_provider: "anthropic",
      quick_model: "claude-haiku-4-5",
      deep_model: "claude-sonnet-5",
      market_profile: "auto",
      output_language: "Korean",
    },
    context_bundle_status: "ok",
    context_bundle_summary: "ok | ok 7",
    current_report_section: "news_report",
  },
  {
    run_id: "mock-e5f6a7b8",
    status: "queued",
    created_at: "2026-08-02T09:06:40",
    started_at: null,
    completed_at: null,
    ticker: "NVDA",
    asset_type: "stock",
    market_profile: "us",
    selected_analysts: ["market", "news"],
    agent_status: { "시장 분석가": "pending", "뉴스 분석가": "pending" },
    stats: { llm_calls: 0, tool_calls: 0, tokens_in: 0, tokens_out: 0 },
    signal: null,
    error: null,
    queue_position: 1,
    request: {
      ticker: "NVDA",
      analysis_date: "2026-08-01",
      analysts: ["market", "news"],
      research_depth: 1,
      llm_provider: "openai",
      quick_model: "gpt-5.4-mini",
      deep_model: "gpt-5.5",
      market_profile: "us",
      output_language: "Korean",
    },
  },
  {
    run_id: "mock-c9d0e1f2",
    status: "completed",
    created_at: "2026-08-01T08:23:09",
    started_at: "2026-08-01T08:23:09",
    completed_at: "2026-08-01T08:42:35",
    ticker: "000660.KS",
    asset_type: "stock",
    market_profile: "kr",
    selected_analysts: ["market", "social", "news", "fundamentals"],
    agent_status: { ...ALL_DONE },
    stats: { llm_calls: 24, tool_calls: 0, tokens_in: 488_942, tokens_out: 94_577 },
    signal: "Underweight",
    wall_time_summary:
      "Analyst wall time: Market 56.19s | Sentiment 45.24s | News 43.33s | Fundamentals 52.92s",
    error: null,
    request: {
      ticker: "000660.KS",
      analysis_date: "2026-08-01",
      analysts: ["market", "social", "news", "fundamentals"],
      research_depth: 3,
      llm_provider: "deepseek",
      quick_model: "deepseek-v4-flash",
      deep_model: "deepseek-v4-pro",
      market_profile: "auto",
      output_language: "Korean",
    },
    context_bundle_status: "ok",
    context_bundle_summary: "ok | ok 7",
    report_file: "/reports/mock/000660.KS/complete_report.md",
    report_docx_file: "/reports/mock/000660.KS/complete_report.docx",
    structured_report_file: "/reports/structured/kr/000660.KS/2026-08-01.json",
    current_report_section: "final_trade_decision",
  },
  {
    run_id: "mock-13579bdf",
    status: "completed",
    created_at: "2026-07-30T22:56:38",
    started_at: "2026-07-30T22:56:38",
    completed_at: "2026-07-30T23:19:24",
    ticker: "SPY",
    asset_type: "etf",
    market_profile: "us",
    selected_analysts: ["market", "news", "fundamentals"],
    agent_status: { ...ALL_DONE },
    stats: { llm_calls: 21, tool_calls: 2, tokens_in: 352_118, tokens_out: 61_402 },
    signal: "Overweight",
    wall_time_summary:
      "Analyst wall time: Market 41.02s | News 38.77s | Fundamentals 47.31s",
    error: null,
    request: {
      ticker: "SPY",
      analysis_date: "2026-07-30",
      analysts: ["market", "news", "fundamentals"],
      research_depth: 5,
      llm_provider: "google",
      quick_model: "gemini-3.5-flash",
      deep_model: "gemini-3.1-pro-preview",
      market_profile: "us",
      output_language: "Korean",
    },
    report_file: "/reports/mock/SPY/complete_report.md",
    report_docx_file: "/reports/mock/SPY/complete_report.docx",
    structured_report_file: "/reports/structured/us/SPY/2026-07-30.json",
  },
  {
    run_id: "mock-2468ace0",
    status: "failed",
    created_at: "2026-07-29T14:02:10",
    started_at: "2026-07-29T14:02:11",
    completed_at: "2026-07-29T14:03:05",
    ticker: "TSLA",
    asset_type: "stock",
    market_profile: "us",
    selected_analysts: ["market"],
    agent_status: { "시장 분석가": "in_progress" },
    stats: { llm_calls: 1, tool_calls: 0, tokens_in: 12_040, tokens_out: 0 },
    signal: null,
    error: "LLM provider rate limit exceeded (429) — 재시도 한도 초과",
    request: {
      ticker: "TSLA",
      analysis_date: "2026-07-29",
      analysts: ["market"],
      research_depth: 1,
      llm_provider: "openai",
      quick_model: "gpt-5.4-nano",
      deep_model: "gpt-5.2",
      market_profile: "us",
      output_language: "Korean",
    },
  },
];

/* ── 목업 보고서 조회 결과 — reports/lookup 실패 시 폴백 ──────────────── */

export const MOCK_LOOKUP_ITEMS: TradingAgentsReportItem[] = [
  {
    run_id: "mock-c9d0e1f2",
    ticker: "000660.KS",
    ticker_aliases: ["000660", "SK하이닉스"],
    analysis_date: "2026-08-01",
    created_at: "2026-08-01T08:23:09",
    completed_at: "2026-08-01T08:42:35",
    signal: "Underweight",
    market_profile: "kr",
    report_available: true,
    report_docx_available: true,
    structured_report_available: true,
    research_plan: {
      recommendation: "매도(비중 축소)",
      strategic_actions: "반등 구간 분할 청산, 1,550,000원 재탈환 시 재평가",
    },
    trade_plan: {
      trader_action: "SELL",
      entry_price: 1_499_000,
      stop_loss: 1_550_000,
      price_target: 1_320_000,
      time_horizon: "2~4주",
      executive_summary:
        "실적 서프라이즈에도 'sell the news' 급락 — 수급 악화와 밸류에이션 부담으로 단기 비중 축소 권고.",
    },
    variables: {},
  },
  {
    run_id: "mock-13579bdf",
    ticker: "SPY",
    ticker_aliases: ["SPY"],
    analysis_date: "2026-07-30",
    created_at: "2026-07-30T22:56:38",
    completed_at: "2026-07-30T23:19:24",
    signal: "Overweight",
    market_profile: "us",
    report_available: true,
    report_docx_available: true,
    structured_report_available: true,
    research_plan: {
      recommendation: "매수(비중 확대)",
      strategic_actions: "조정 시 분할 매수, 금리 이벤트 전 헤지 유지",
    },
    trade_plan: {
      trader_action: "BUY",
      entry_price: 612.4,
      stop_loss: 596.0,
      price_target: 648.0,
      time_horizon: "1~3개월",
      executive_summary:
        "완화적 매크로와 실적 모멘텀 지속 — 지수 레벨 비중 확대 유지, 변동성 이벤트만 관리.",
    },
    variables: {},
  },
];
