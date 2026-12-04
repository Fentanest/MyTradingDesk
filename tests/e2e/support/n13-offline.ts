/**
 * N13 브라우저 전송 차단 auto fixture.
 *
 * 후보 문서/정적 asset만 로컬 same-origin 서버로 통과시키고 API는 method+path
 * allowlist fixture 또는 명시적 503으로 끝낸다. 알 수 없는 API를 빈 성공으로
 * 만드는 방식과 실제 서버 continue는 기각했다. mutation은 각 spec이 소유한
 * page.route가 없으면 실패한다.
 */

import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { expect, test as base } from "./authenticated";

type NetworkCounters = {
  fixtureRequests: number;
  deniedReads: number;
  deniedMutations: number;
  deniedWebSockets: number;
  externalRequests: number;
  deniedMutationRequests: string[];
  unexpectedRequests: string[];
};

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const gatewayOrigin = new URL(gateway).origin;
const artifactDir = process.env.N13_ARTIFACT_DIR ?? "/tmp/n13-step1-artifacts";

function json(body: unknown, status = 200) {
  return { status, contentType: "application/json", body: JSON.stringify(body) };
}

function quoteFixture(url: URL) {
  const market = url.searchParams.get("market") ?? "regular";
  const codes = (url.searchParams.get("codes") ?? "005930").split(",").filter(Boolean);
  if (url.searchParams.get("include_stale") === "true") {
    const canonicalMarket = market === "kr" ? "kr" : "us";
    const axis = canonicalMarket === "kr"
      ? url.searchParams.get("venue") ?? "unified"
      : url.searchParams.get("session") ?? "regular";
    return {
      source: "n13-offline",
      market: canonicalMarket,
      quote_axis: axis,
      quotes: codes.map((code, index) => ({
        kind: "snapshot",
        market: canonicalMarket,
        symbol: code,
        quote_axis: axis,
        price: /^[0-9]{6}$/.test(code) ? 80_000 + index * 100 : 250 + index,
        source: "feed_snapshot",
        price_date: "2026-09-07",
        quoted_at: "2026-09-07T01:00:00Z",
        observed_at: "2026-09-07T01:00:01Z",
        stale_reason: "n13_offline_fixture",
        durable_at: "2026-09-07T01:00:02Z",
      })),
    };
  }
  return {
    source: "n13-offline",
    quotes: codes.map((code, index) => ({
      code,
      market: /^[0-9]{6}$/.test(code) ? "kospi" : "us",
      feed_mode: market === "J" ? "krx" : market === "NX" ? "nxt" : market === "UN" ? "unified" : market,
      price: /^[0-9]{6}$/.test(code) ? 80_000 + index * 100 : 250 + index,
      change: 1_000,
      change_pct: 1.25,
      trade_volume: 10,
      acc_volume: 1_000,
      turnover: 80_000_000,
      open: /^[0-9]{6}$/.test(code) ? 79_000 : 248,
      high: /^[0-9]{6}$/.test(code) ? 81_000 : 252,
      low: /^[0-9]{6}$/.test(code) ? 78_500 : 247,
      trade_time: "100000",
      session: market,
      recv_ts: Date.now(),
      present: true,
      strength: 101,
    })),
  };
}

function orderbookFixture(url: URL) {
  const code = (url.searchParams.get("codes") ?? "005930").split(",")[0];
  const us = !/^[0-9]{6}$/.test(code);
  const basePrice = us ? 250 : 80_000;
  const unit = us ? 0.1 : 100;
  const askPrices = Array.from({ length: 10 }, (_, index) => basePrice + unit * (10 - index));
  const bidPrices = Array.from({ length: 10 }, (_, index) => basePrice - unit * (index + 1));
  const quantities = Array.from({ length: 10 }, (_, index) => (index + 1) * 10);
  const display = url.searchParams.get("include_stale") === "true";
  const market = us ? "us" : "kr";
  const axis = (us ? url.searchParams.get("session") : url.searchParams.get("venue")) ?? (us ? "regular" : "unified");
  return {
    source: "n13-offline",
    ...(display ? { market, quote_axis: axis } : {}),
    orderbooks: [{
      stock_code: code,
      ...(display ? { quote_axis: axis, price_date: "2026-09-07", quoted_at: us ? "2026-09-07T14:00:00Z" : "2026-09-07T01:00:00Z", source: "feed_snapshot", kind: "snapshot", display_only: true, query_failed: false } : {}),
      market: url.searchParams.get("market") ?? "UN",
      ask_prices: askPrices,
      ask_volumes: quantities,
      bid_prices: bidPrices,
      bid_volumes: [...quantities].reverse(),
      total_ask_volume: 550,
      total_bid_volume: 550,
      hotime: "100000",
      tz: us ? "America/New_York" : "Asia/Seoul",
      date: "20260907",
      recv_ts: Date.now(),
      present: true,
    }],
  };
}

const deniedReadOwners: Array<[RegExp, string]> = [
  [/^\/api\/(context|symbols)(\/|$)/, "desk ancillary read"],
  [/^\/api\/(domestic-stock|overseas-stock)\/(quote|account|order)(\/|$)/, "desk broker-shaped fixture denial"],
  [/^\/api\/overseas-stock\/capabilities(\/|$)/, "desk overseas capability read"],
  [/^\/api\/markets\/overseas\/session-authority(\/|$)/, "desk US session authority read"],
  [/^\/api\/markets\/(trends|realtime\/(vi|market-status|minute-candles|daily-candles))(\/|$)/, "desk optional market read"],
  [/^\/api\/markets\/realtime\/status(\/|$)/, "desk optional stream status read"],
  [/^\/api\/markets\/overseas\/candles(\/|$)/, "desk overseas candle read"],
  [/^\/api\/account(\/|$)/, "desk account read"],
  [/^\/api\/backtest(\/|$)/, "backtester inactive job read"],
  [/^\/api\/auto-trading\/(dry-run|live-order)(\/|$)/, "workspace inactive job read"],
  [/^\/api\/execution\/providers(\/|$)/, "desk execution provider read"],
  [/^\/api\/execution\/live-orders(\/|$)/, "desk execution live-order read (read-only GET)"],
  [/^\/api\/trading-agents\/reports\/lookup(\/|$)/, "desk analysis report read"],
];

const chartCacheViewResponseFields = new Map([
  ["/api/markets/chart-cache/views/attach", "attached"],
  ["/api/markets/chart-cache/views/renew", "renewed"],
  ["/api/markets/chart-cache/views/detach", "detached"],
]);

function fixtureFor(method: string, url: URL) {
  const pathname = url.pathname.replace(/^\/(trading|backtest|watch-live)(?=\/api\/)/, "");
  if (method !== "GET") return { kind: "mutation" as const, pathname };
  if (pathname === "/api/auth/status") return { kind: "fixture" as const, response: json({ authenticated: false, mode: "prod", mode_display: "실전투자", can_switch_mode: false, cooldown_remaining: 0 }) };
  if (pathname === "/api/settings/chart-cache") {
    return { kind: "fixture" as const, response: json({
      release_policy: "close_only",
      idle_ttl_sec: null,
      disconnect_reclaim_sec: 180,
      heartbeat_interval_sec: 30,
      status: null,
      status_unavailable: false,
    }) };
  }
  if (pathname === "/api/strategies") return { kind: "fixture" as const, response: json({ strategies: [] }) };
  if (pathname === "/api/files/templates") return { kind: "fixture" as const, response: json({ success: true, data: [], templates: [], total: 0 }) };
  if (pathname === "/api/symbols/overseas/search" || (pathname === "/api/symbols/search" && url.searchParams.get("market") === "us")) return { kind: "fixture" as const, response: json({ items: [
    { symbol: "AAPL", name: "Apple", exchange: "NAS" },
    { symbol: "IBM", name: "IBM", exchange: "NYS" },
    { symbol: "KO", name: "Coca-Cola", exchange: "NYS" },
  ].filter(item => item.symbol === url.searchParams.get("q")?.toUpperCase()) }) };
  if (pathname === "/api/markets/watchlists/domestic") return { kind: "fixture" as const, response: json({ status: "success", data: { market: "domestic", configured: true, count: 1, entries: [{ code: "005930", name: "삼성전자", exchange: "kospi", symbol_verified: true }] } }) };
  if (pathname === "/api/markets/watchlists/overseas") return { kind: "fixture" as const, response: json({ status: "success", data: { market: "overseas", configured: true, count: 1, entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS", daytimeExchange: "BAQ", orderExchange: "NASD", productTypeCode: "512", sector: "Technology", realtimeKey: "AAPL", daytimeRealtimeKey: "RBAQAAPL" }] } }) };
  if (pathname === "/api/markets/realtime/prices") return { kind: "fixture" as const, response: json(quoteFixture(url)) };
  if (pathname === "/api/markets/realtime/recent-trades") {
    const market = url.searchParams.get("market");
    const code = url.searchParams.get("code");
    const axis = url.searchParams.get(market === "kr" ? "venue" : "session");
    const allowedAxes = market === "kr" ? ["krx", "nxt", "unified"] : ["daytime", "premarket", "regular", "after"];
    if ((market !== "kr" && market !== "us") || !code || !axis || !allowedAxes.includes(axis)) {
      return { kind: "fixture" as const, response: json({ error: "market, code and axis required" }, 400) };
    }
    const status = market === "us" && axis === "daytime" ? "unsupported" : "empty";
    return { kind: "fixture" as const, response: json({ market, code, axis, status, trades: [] }) };
  }
  if (pathname === "/api/markets/realtime/auction-indication") return { kind: "fixture" as const, response: json({ schema_version: 1, capabilities: [], items: [] }) };
  if (pathname === "/api/markets/realtime/orderbook") return { kind: "fixture" as const, response: json(orderbookFixture(url)) };
  if (pathname === "/api/markets/realtime/stream" || pathname === "/api/markets/realtime/orderbook-stream") return { kind: "fixture" as const, response: { status: 204, body: "" } };
  const denied = deniedReadOwners.find(([pattern]) => pattern.test(pathname));
  if (denied) return { kind: "denied-read" as const, pathname, owner: denied[1] };
  return { kind: "unknown" as const, pathname };
}

export const test = base.extend<{ n13Network: NetworkCounters }>({
  n13Network: [async ({ context }, use, testInfo) => {
    let customStrategies: unknown[] = [];
    const counters: NetworkCounters = {
      fixtureRequests: 0,
      deniedReads: 0,
      deniedMutations: 0,
      deniedWebSockets: 0,
      externalRequests: 0,
      deniedMutationRequests: [],
      unexpectedRequests: [],
    };
    await context.routeWebSocket("**/*", async (webSocket) => {
      const url = new URL(webSocket.url());
      const gatewayUrl = new URL(gateway);
      if (url.host !== gatewayUrl.host) {
        counters.externalRequests += 1;
        counters.unexpectedRequests.push(`WS ${url.href}`);
      } else {
        counters.deniedWebSockets += 1;
      }
      await webSocket.close({ code: 1008, reason: "N13 offline fixture" });
    });
    const fixtureStartedAt = Date.now();
    const routeOnce = async (route: import("@playwright/test").Route) => {
      const request = route.request();
      const url = new URL(request.url());
      if (url.protocol === "data:" || url.protocol === "blob:") return route.continue();
      if (url.origin !== gatewayOrigin) {
        counters.externalRequests += 1;
        counters.unexpectedRequests.push(`${request.method()} ${url.href}`);
        return route.abort("blockedbyclient");
      }
      if (!url.pathname.includes("/api/") && url.pathname !== "/api") return route.fallback();
      const pathname = url.pathname.replace(/^\/(trading|backtest|watch-live)(?=\/api\/)/, "");
      if (pathname === "/api/markets/realtime/minute-candles/cancel" && request.method() === "POST") {
        const body = request.postDataJSON() as { request_id?: unknown };
        counters.fixtureRequests += 1;
        return route.fulfill(typeof body.request_id === "string" && body.request_id.length > 0
          ? json({ state: "cancelled", gate_closed: true, core_ack: true })
          : json({ error: "request_id_required" }, 400));
      }
      const chartCacheViewResponseField = chartCacheViewResponseFields.get(pathname);
      if (request.method() === "POST" && chartCacheViewResponseField) {
        counters.fixtureRequests += 1;
        let body: { view_id?: unknown; generation?: unknown; keys?: unknown } | null;
        try {
          body = request.postDataJSON();
        } catch {
          return route.fulfill(json({ error: "invalid_chart_cache_view" }, 400));
        }
        const valid = typeof body?.view_id === "string" && body.view_id.length > 0
          && typeof body.generation === "number" && Number.isInteger(body.generation) && body.generation > 0
          && (chartCacheViewResponseField !== "attached" || Array.isArray(body.keys));
        return route.fulfill(valid
          ? json({ [chartCacheViewResponseField]: true, ...(chartCacheViewResponseField === "renewed" ? { expired: false } : {}) })
          : json({ error: "invalid_chart_cache_view" }, 400));
      }
      if (pathname === "/api/workspace/backtester/stocks" && request.method() === "GET") {
        counters.fixtureRequests += 1;
        return route.fulfill(json({ status: "success", data: { user: "n13-fixture", mode: "prod", count: 0, entries: [] } }));
      }
      if (pathname === "/api/workspace/strategy-builder/custom-strategies") {
        if (request.method() === "POST") {
          const body = request.postDataJSON() as { strategies?: unknown[] };
          customStrategies = Array.isArray(body.strategies) ? body.strategies : [];
        } else if (request.method() !== "GET") {
          counters.deniedMutations += 1;
          counters.deniedMutationRequests.push(`${request.method()} ${url.pathname}${url.search}`);
          return route.fulfill(json({ error: "n13_custom_strategy_method_denied" }, 405));
        }
        counters.fixtureRequests += 1;
        return route.fulfill(json({ status: "success", data: { user: "n13-fixture", mode: "prod", count: customStrategies.length, strategies: customStrategies } }));
      }
      const match = fixtureFor(request.method(), url);
      if (match.kind === "fixture") {
        counters.fixtureRequests += 1;
        return route.fulfill(match.response);
      }
      if (match.kind === "denied-read") {
        counters.deniedReads += 1;
        return route.fulfill(json({ error: "n13_fixture_unavailable", owner: match.owner, path: match.pathname }, 503));
      }
      if (match.kind === "mutation") {
        counters.deniedMutations += 1;
        counters.deniedMutationRequests.push(`${request.method()} ${url.pathname}${url.search}`);
        return route.fulfill(json({ error: "n13_mutation_not_owned_by_spec", path: match.pathname }, 451));
      }
      counters.externalRequests += 1;
      counters.unexpectedRequests.push(`${request.method()} ${url.pathname}${url.search}`);
      return route.fulfill(json({ error: "n13_unknown_api", path: match.pathname }, 599));
    };
    await context.route("**/*", async (route) => {
      try {
        return await routeOnce(route);
      } catch (error) {
        // 원인 미확정 경합(R6 검수): 같은 요청이 이미 처리됐다는 오류는 삼키지 않고, 다음 발생 때 원인을 좁힐
        // 사실(요청·시험·경과 시각·그 순간 페이지 주소)을 붙여 그대로 다시 던진다. 통과 조건은 바뀌지 않는다.
        if (error instanceof Error && error.message.includes("Route is already handled")) {
          const request = route.request();
          let pageUrl = "unknown";
          try { pageUrl = request.frame().url(); } catch { /* service worker or detached frame */ }
          throw new Error(`${error.message} [n13-offline] ${request.method()} ${request.url()} · test "${testInfo.title}" · ${Date.now() - fixtureStartedAt}ms after fixture start · page ${pageUrl}`, { cause: error });
        }
        throw error;
      }
    });

    await use(counters);
    mkdirSync(path.join(artifactDir, "network-tests"), { recursive: true });
    writeFileSync(
      path.join(artifactDir, "network-tests", `${testInfo.project.name}-${testInfo.testId.replace(/[^a-zA-Z0-9_.-]/g, "_")}.json`),
      `${JSON.stringify(counters, null, 2)}\n`,
    );
    expect(counters.externalRequests, "외부·알 수 없는 API 요청").toBe(0);
    expect(counters.deniedMutations, "spec이 소유하지 않은 mutation").toBe(0);
  }, { auto: true }],
});

export { expect };
