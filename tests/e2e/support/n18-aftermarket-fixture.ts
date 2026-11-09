import { readFileSync } from "node:fs";
import path from "node:path";
import { brokerCapabilities } from "./broker-capabilities.generated";
import type { Page, Route } from "@playwright/test";

export const N18_AFTERMARKET_WARNING = "KRX 장후 시간외 자료 상태 미확인";
export const N18_A0_REASON = "국내 저녁 주문 지원을 확인 중이므로 16시부터 20시까지 신규·정정·보호·예약 주문을 전송하지 않습니다";

type Axis = "J" | "NX" | "UN";
type SupportMode = "pre_effective" | "unavailable" | "calendar_unverified" | "missing" | "invalid";
type SeriesMode = "rows" | "axis_empty" | "expired";

type Gate = {
  axis: Axis;
  entered: number;
  finished: number;
  release: () => void;
  promise: Promise<void>;
};

export type N18AftermarketFixture = {
  supportMode: SupportMode;
  seriesMode: SeriesMode;
  tradingDate: string;
  selectedAxis: Axis;
  executeCalls: number;
  cancelCalls: number;
  previewCalls: number;
  compInterestBrokerCalls: number;
  compInterestQueries: URLSearchParams[];
  capabilityProviders: string[];
  holdAxis: (axis: Axis) => Gate;
};

const json = (body: unknown, status = 200) => ({
  status,
  contentType: "application/json",
  body: JSON.stringify(body),
});

function venue(axis: Axis) {
  return axis === "J" ? "krx" : axis === "NX" ? "nxt" : "unified";
}

function support(fixture: N18AftermarketFixture) {
  if (fixture.supportMode === "missing") return undefined;
  if (fixture.supportMode === "invalid") {
    return {
      schema_version: 9,
      scope: "krx_aftermarket_extension",
      fact_revision: "n18-broker-facts-20260919",
      effective_from: "20260914",
      trading_date: fixture.tradingDate,
      state: "available",
      reason: "guessed",
    };
  }
  if (fixture.supportMode === "pre_effective") {
    return {
      schema_version: 1,
      scope: "krx_aftermarket_extension",
      fact_revision: "n18-broker-facts-20260919",
      effective_from: "20260914",
      trading_date: fixture.tradingDate,
      state: "not_effective",
      reason: "before_effective_date",
    };
  }
  return {
    schema_version: 1,
    scope: "krx_aftermarket_extension",
    fact_revision: "n18-broker-facts-20260919",
    effective_from: "20260914",
    trading_date: fixture.tradingDate,
    state: "unavailable",
    reason: fixture.supportMode === "calendar_unverified" ? "calendar_unverified" : "contracts_pending",
  };
}

function attachSupport(payload: Record<string, unknown>, fixture: N18AftermarketFixture) {
  const value = support(fixture);
  if (value !== undefined) payload.aftermarket_support = value;
  return payload;
}

function seriesPayload(fixture: N18AftermarketFixture, axis: Axis, period: string) {
  const rows = fixture.seriesMode === "axis_empty" ? [] : [
    { ts: 1_789_344_000, date: fixture.tradingDate, o: 69_000, h: 71_000, l: 68_500, c: 70_000, v: 1000, unsettled: false, finality: "final", capture_coverage: "complete", source: "n18-offline" },
    { ts: 1_789_430_400, date: fixture.tradingDate, o: 70_000, h: 72_000, l: 69_500, c: 71_000, v: 1200, unsettled: true, finality: "forming", capture_coverage: "complete", source: "n18-offline" },
  ];
  const payload: Record<string, unknown> = {
    source: "n18-offline",
    venue: venue(axis),
    period,
    candles: rows,
    unsettled_count: rows.length ? 1 : 0,
    unsettled_source: rows.length ? "n18-offline" : null,
    error: "",
    empty_reason: rows.length ? "" : "선택 축에 저장된 봉이 없습니다",
    empty_kind: rows.length ? "" : "axis_empty",
    latest_bar_date: rows.length ? fixture.tradingDate : null,
    axis_stale_days: rows.length ? 0 : null,
    current_bar_state: fixture.seriesMode === "expired" ? "missing_retryable" : rows.length ? "present" : "not_expected",
    current_bar_ts: fixture.seriesMode === "expired" || !rows.length ? null : rows.at(-1)?.ts,
    expected_bucket: fixture.tradingDate,
    state_as_of: "2026-09-14T09:00:00Z",
    retry_at: "2026-09-14T09:01:00Z",
    current_bar_source: fixture.seriesMode === "expired" ? "" : "n18-offline",
    trading_date: fixture.tradingDate,
    expected_source_axis: axis === "J" ? "K" : axis === "NX" ? "N" : "U",
    live_leg_outcome: fixture.seriesMode === "expired" ? "error" : rows.length ? "bars" : "no_row",
    live_leg_rows: rows.length,
    skipped_reason: "",
    provider_error_class: fixture.seriesMode === "expired" ? "cache_authority_expired" : "",
    provider_error_message: "",
    current_bar_finality: fixture.seriesMode === "expired" ? null : rows.length ? "forming" : null,
    current_bar_capture_coverage: fixture.seriesMode === "expired" ? null : rows.length ? "complete" : null,
  };
  if (fixture.seriesMode === "expired") {
    payload.intraday_evidence_result = { error: "cache_authority_expired", evidence: null };
  }
  return attachSupport(payload, fixture);
}

function shiftTodayFixture(axis: Axis, symbol: string, dateDigits: string) {
  const source = path.resolve(__dirname, `../../../apps/open-trading-api/api-gateway-go/handlers/testdata/n13-u11-today-${axis}.json`);
  const dto = JSON.parse(readFileSync(source, "utf8")) as Record<string, any>;
  const base = Date.parse("2026-09-04T00:00:00Z");
  const isoDate = `${dateDigits.slice(0, 4)}-${dateDigits.slice(4, 6)}-${dateDigits.slice(6, 8)}`;
  const deltaSeconds = (Date.parse(`${isoDate}T00:00:00Z`) - base) / 1000;
  const shift = (value: number | null) => value == null ? null : value + deltaSeconds;
  const shiftRFC3339 = (value: string | null) => value == null ? null : new Date(Date.parse(value) + deltaSeconds * 1000).toISOString();

  dto.symbol = symbol;
  dto.trading_date = isoDate;
  dto.as_of = shiftRFC3339(dto.as_of);
  dto.data_as_of = shiftRFC3339(dto.data_as_of);
  dto.realtime_asof = shiftRFC3339(dto.realtime_asof);
  dto.latest_bar_date = dateDigits;
  dto.window = { start_ts: shift(dto.window.start_ts), end_ts: shift(dto.window.end_ts) };
  dto.expected_slots = dto.expected_slots.map((slot: Record<string, any>) => ({ ...slot, ts: shift(slot.ts), ts_end: shift(slot.ts_end), settled_at: shift(slot.settled_at) }));
  dto.source_slots = dto.source_slots.map((slot: Record<string, any>) => ({ ...slot, ts: shift(slot.ts), ts_end: shift(slot.ts_end), settled_at: shift(slot.settled_at) }));
  dto.execution_windows = dto.execution_windows.map((window: Record<string, any>) => ({ ...window, start_ts: shift(window.start_ts), end_ts: shift(window.end_ts) }));
  dto.candles = dto.candles.map(({ open, high, low, close, volume, ...rest }: Record<string, any>) => ({ ...rest, ts: shift(rest.ts), o: open, h: high, l: low, c: close, v: volume }));
  dto.coverage.missing_slots = dto.coverage.missing_slots.map((slot: Record<string, any>) => ({ ...slot, ts: shift(slot.ts) }));
  dto.current_bar_ts = shift(dto.current_bar_ts);
  dto.calendar_proof.dates = dto.calendar_proof.dates.map((date: Record<string, any>) => ({
    ...date,
    date: isoDate,
    proof_id: String(date.proof_id).replaceAll("2026-09-04", isoDate),
  }));
  dto.calendar_axes = dto.calendar_axes.map((entry: Record<string, any>) => ({
    ...entry,
    proof_id: typeof entry.proof_id === "string" ? entry.proof_id.replaceAll("2026-09-04", isoDate) : entry.proof_id,
  }));
  return dto;
}

function todayPayload(fixture: N18AftermarketFixture, axis: Axis, symbol: string) {
  const dto = shiftTodayFixture(axis, symbol, fixture.tradingDate);
  if (fixture.seriesMode === "axis_empty") {
    dto.candles = [];
    dto.coverage.observed_count = 0;
    dto.coverage.missing_slots = dto.expected_slots.map((slot: Record<string, any>) => ({ ts: slot.ts, reason: "missing_required_source_slot" }));
    dto.coverage_status = "partial";
    dto.window_status = "no_data";
    dto.day_final = false;
    dto.empty_kind = "axis_empty";
    dto.empty_reason = "선택 축의 당일 봉이 없습니다";
  }
  if (fixture.seriesMode === "expired") {
    dto.current_bar_state = "missing_retryable";
    dto.current_bar_ts = null;
    dto.expected_bucket = null;
    dto.day_final = false;
    dto.coverage_status = "partial";
    dto.window_status = "partial";
    dto.intraday_evidence_result = { error: "cache_authority_expired", evidence: null };
  }
  return attachSupport(dto, fixture);
}

async function maybeWaitForGate(fixture: N18AftermarketFixture, axis: Axis) {
  const gate = (fixture as N18AftermarketFixture & { gate?: Gate }).gate;
  if (!gate || gate.axis !== axis) return;
  gate.entered += 1;
  await gate.promise;
  gate.finished += 1;
}

function pendingOrders() {
  return {
    status: "success",
    data: {
      total_count: 1,
      orders: [{
        stock_code: "005930",
        order_no: "N18-CANCEL-FIXTURE",
        org_no: "00000",
        orgordno: "",
        order_time: "155500",
        order_type: "매수",
        order_price: 70000,
        order_qty: 2,
        filled_qty: 0,
        unfilled_qty: 2,
        order_venue: "KRX",
        requested_venue: "KRX",
        hogagb: "00",
        resolved_order_type_label: "지정가",
      }],
    },
  };
}

function capability(fixture: N18AftermarketFixture, provider: string) {
  return attachSupport({
    broker: provider,
    broker_capabilities: brokerCapabilities(provider),
    profile: "prod",
    stock_code: "005930",
    action: "BUY",
    routing_mode: provider === "ls" ? "explicit_exchange" : provider === "toss" ? "account_level" : "sor_supported",
    allowed_venues: [],
    venue_order_types: {},
    default_venue: "",
    nxt_membership: "Unknown",
    market_trading_date: fixture.tradingDate,
    confirmation_scope_id: `kr:${fixture.tradingDate}:n18`,
    basis: fixture.supportMode === "calendar_unverified" ? "unverified" : "rule_projected",
    calendar_state: fixture.supportMode === "calendar_unverified" ? "Unknown" : "KnownOpen",
    capability_revision: `${provider}:${fixture.tradingDate}:n18-a1f`,
    block_reason: fixture.supportMode === "calendar_unverified" ? "거래일·세션 권위를 확인할 수 없어 주문을 전송하지 않습니다" : N18_A0_REASON,
  }, fixture);
}

function a0Blocked(at: string) {
  return at.slice(0, 10) >= "2026-09-14" && at.slice(11, 19) >= "16:00:00" && at.slice(11, 19) < "20:00:00";
}

async function fulfillOwnedRoute(route: Route, fixture: N18AftermarketFixture) {
  const request = route.request();
  const url = new URL(request.url());
  const pathname = url.pathname.replace(/^\/(trading|backtest|watch-live)(?=\/api\/)/, "");
  const method = request.method();

  if (pathname === "/api/auth/status" && method === "GET") {
    return route.fulfill(json({ authenticated: true, mode: "prod", mode_display: "실전투자", hts_id: "n18-offline", can_switch_mode: false, cooldown_remaining: 0 }));
  }
  if (pathname === "/api/execution/live-orders" && method === "GET") return route.fulfill(json({ enabled: true }));
  if (pathname === "/api/execution/providers" && method === "GET") {
    return route.fulfill(json({ providers: ["kis", "kiwoom", "ls", "toss"].map((provider) => ({ provider, label: provider.toUpperCase(), profiles: ["prod"], fill_kind: "native" })), default_provider: "kis", default_profile: "prod" }));
  }
  if (pathname.startsWith("/api/markets/realtime/daily-candles/") && method === "GET") {
    const axis = (url.searchParams.get("market") ?? "UN") as Axis;
    fixture.selectedAxis = axis;
    await maybeWaitForGate(fixture, axis);
    return route.fulfill(json(seriesPayload(fixture, axis, url.searchParams.get("period") ?? "D"))).catch(() => {});
  }
  if (pathname.startsWith("/api/markets/realtime/minute-candles/") && method === "GET") {
    const axis = (url.searchParams.get("market") ?? "UN") as Axis;
    fixture.selectedAxis = axis;
    await maybeWaitForGate(fixture, axis);
    const symbol = pathname.split("/").pop() ?? "005930";
    const body = url.searchParams.get("window") === "today"
      ? todayPayload(fixture, axis, symbol)
      : seriesPayload(fixture, axis, url.searchParams.get("period") ?? "1m");
    return route.fulfill(json(body)).catch(() => {});
  }
  if (pathname === "/api/domestic-stock/order/capability" && method === "GET") {
    const provider = request.headers()["x-execution-broker"] ?? "kis";
    fixture.capabilityProviders.push(provider);
    return route.fulfill(json(capability(fixture, provider)));
  }
  if (pathname === "/api/domestic-stock/order/preview" && method === "POST") {
    fixture.previewCalls += 1;
    const provider = request.headers()["x-execution-broker"] ?? "kis";
    const cap = capability(fixture, provider);
    return route.fulfill(json({ capability: cap, capability_revision: cap.capability_revision, resolved_venue: "", resolved_order_type_code: "", resolved_order_type_label: "", normalized_price: 0, blocked: true, block_reason: N18_A0_REASON }));
  }
  if (pathname === "/api/domestic-stock/order/execute" && method === "POST") {
    fixture.executeCalls += 1;
    return route.fulfill(json({ status: "error", code: "n18_domestic_evening_blocked", sent: false, message: N18_A0_REASON }, 422));
  }
  if (pathname === "/api/domestic-stock/order/cancel" && method === "POST") {
    fixture.cancelCalls += 1;
    return route.fulfill(json({ status: "success", success: true, sent: false, message: "offline cancel fixture" }));
  }
  if (pathname === "/api/domestic-stock/order/account" && method === "GET") {
    return route.fulfill(json({ status: "success", data: { deposit: { deposit: 10_000_000, total_eval: 10_000_000, purchase_amount: 0, eval_amount: 0, profit_loss: 0 }, holdings: [], holdings_count: 0 } }));
  }
  if (pathname === "/api/domestic-stock/account/info" && method === "GET") {
    return route.fulfill(json({ status: "success", data: { account_no: "1234567801", account_no_full: "1234567801", prod_code: "01", provider_display: "오프라인 계좌" } }));
  }
  if (pathname.startsWith("/api/domestic-stock/account/buyable/") && method === "GET") {
    return route.fulfill(json({ status: "success", data: { amount: 10_000_000, quantity: 100 } }));
  }
  if (pathname === "/api/domestic-stock/order/pending" && method === "GET") {
    return route.fulfill(json(pendingOrders()));
  }
  if (pathname === "/api/domestic-stock/order/history" && method === "GET") {
    return route.fulfill(json({ status: "success", data: { total_count: 0, orders: [] } }));
  }
  if (pathname === "/api/domestic-stock/quote/comp-interest" && method === "GET") {
    fixture.compInterestQueries.push(new URLSearchParams(url.search));
    const mode = url.searchParams.get("mode") ?? request.headers()["x-trade-mode"] ?? "prod";
    const dataGB = url.searchParams.get("DATA_GB") ?? url.searchParams.get("data_gb") ?? "";
    if (mode !== "prod") return route.fulfill(json({ status: "error", message: "comp-interest is unavailable in paper mode" }, 400));
    if (!dataGB.trim()) return route.fulfill(json({ status: "error", message: "DATA_GB is required and must be one of 1, 2, or 3" }, 400));
    if (!["1", "2", "3"].includes(dataGB)) return route.fulfill(json({ status: "error", message: "DATA_GB must be one of 1, 2, or 3" }, 400));
    fixture.compInterestBrokerCalls += 1;
    return route.fulfill(json({ rt_cd: "0", tr_id: "HHPST070200C0", query: { DATA_GB: dataGB }, output: [], output1: [], output2: [] }));
  }
  if (pathname === "/api/n18/guard-preview" && method === "GET") {
    const at = url.searchParams.get("at") ?? "";
    return route.fulfill(json({ at, a0_blocked: a0Blocked(at), sent: false }));
  }
  return route.fallback();
}

export async function installN18AftermarketFixture(page: Page): Promise<N18AftermarketFixture> {
  const fixture: N18AftermarketFixture & { gate?: Gate } = {
    supportMode: "unavailable",
    seriesMode: "rows",
    tradingDate: "20260914",
    selectedAxis: "UN",
    executeCalls: 0,
    cancelCalls: 0,
    previewCalls: 0,
    compInterestBrokerCalls: 0,
    compInterestQueries: [],
    capabilityProviders: [],
    holdAxis(axis) {
      let release!: () => void;
      const promise = new Promise<void>((resolve) => { release = resolve; });
      const gate: Gate = { axis, entered: 0, finished: 0, release, promise };
      fixture.gate = gate;
      return gate;
    },
  };
  await page.addInitScript(() => {
    localStorage.setItem("execution-broker-provider", "kis");
    localStorage.setItem("execution-account-profile", "prod");
  });
  await page.route("**/api/**", (route) => fulfillOwnedRoute(route, fixture));
  return fixture;
}
