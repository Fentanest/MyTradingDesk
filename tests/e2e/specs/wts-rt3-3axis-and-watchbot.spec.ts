// All market, execution and watchlist requests are isolated by the N13 fixture.
import { brokerCapabilities } from "../support/broker-capabilities.generated";
import { test, expect } from "../support/n13-offline";
test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

test("RT3 desk switches three axes and keeps bot membership outside manual saves", async ({ page, n13Network }) => {
  const demands: Array<{ stream: string; axis: string; tab: string; selected: string; sidebar: string[] }> = [];
  const posts: string[][] = [];
  let manual = [
    { code: "005930", name: "삼성전자", exchange: "kospi", symbol_verified: true },
    { code: "035420", name: "네이버", exchange: "kospi", symbol_verified: true },
  ];
  const date = new Date("2026-09-04T01:00:00Z");
  await page.clock.setFixedTime(date);
  await page.route(/\/api\/auto-trading\/(?:live-order|dry-run)\/jobs(?:\/[^?]+)?(?:\?|$)/, route => {
    const url = new URL(route.request().url());
    const live = url.pathname.includes("/live-order/");
    const code = live ? "000660" : "051910";
    const stocks = [
      { code, name: live ? "SK하이닉스" : "LG화학", exchange: "kospi" },
      { code: "005930", name: "삼성전자", exchange: "kospi" },
    ];
    const data = url.pathname.endsWith("/jobs") ? { jobs: [{ id: code, enabled: true }] }
      : { config: { enabled: true, dry_run: !live, stocks } };
    return route.fulfill({ json: { status: "success", data } });
  });
  await page.route("**/api/markets/watchlists/domestic", async route => {
    if (route.request().method() === "POST") {
      manual = route.request().postDataJSON().entries;
      posts.push(manual.map(row => row.code));
      manual = manual.map(row => ({ ...row, symbol_verified: true }));
    }
    await route.fulfill({ json: { status: "success", data: { configured: true, entries: manual } } });
  });
  await page.route(/\/api\/markets\/realtime\/(?:orderbook-)?stream\?/, async route => {
    const { pathname, searchParams: q } = new URL(route.request().url());
    const axis = q.get("market") ?? "";
    const selected = q.get("selected_code") ?? "";
    const sidebar = (q.get("sidebar_codes") ?? "").split(",").filter(Boolean);
    demands.push({ stream: pathname.split("/").at(-1)!, axis, tab: q.get("tab_id") ?? "", selected, sidebar });
    const state = { subscription_state: "demand_overflow", data_state: "last_known_absent" };
    const states = Object.fromEntries((q.get("codes") ?? "").split(",").map(code => [code, state]));
    const body = `event: axis\ndata: ${JSON.stringify({ serving: true, states })}\n\nevent: subscription\ndata: ${JSON.stringify({ serving: true, states })}\n\n`;
    await route.fulfill({ contentType: "text/event-stream", body });
  });
  await page.goto("/trading/markets", { waitUntil: "domcontentloaded" });
  const row = (code: string) => page.locator(`[data-desk-symbol="${code}"]`);
  await expect(row("005930")).toHaveAttribute("data-desk-list-source", "both");
  await expect(row("000660")).toHaveAttribute("data-desk-list-source", "watch_bot");
  await expect(row("000660")).toContainText("실전봇");
  await expect(row("051910")).toContainText("모의봇");

  const expectedSidebar = ["000660", "005930", "035420", "051910"];
  const leaseKeys = new Map<string, string>();
  for (const [axis, label] of [["J", "정규장"], ["NX", "NXT"], ["UN", "통합"]]) {
    await page.locator(".ds-topbar").getByRole("button", { name: label, exact: true }).click();
    await expect(page.locator("[data-desk-selected-code]")).toHaveAttribute("data-desk-selected-session", axis);
    const expected = (entry: typeof demands[number]) => entry.axis === axis && entry.selected === "005930" &&
      entry.sidebar.join(",") === expectedSidebar.join(",");
    await expect.poll(() => new Set(demands.filter(expected).map(entry => entry.stream)).size).toBe(2);
    for (const stream of ["stream", "orderbook-stream"]) {
      const tab = demands.find(entry => expected(entry) && entry.stream === stream)!.tab;
      expect(tab).toBeTruthy();
      if (leaseKeys.has(stream)) expect(tab).toBe(leaseKeys.get(stream));
      leaseKeys.set(stream, tab);
    }
    const overflow = row("005930").locator('[data-subscription-state="demand_overflow"][data-data-state="last_known_absent"]');
    await expect(overflow).toHaveText("한도 초과");
    await expect(page.locator('[data-desk-orderbook-badges] [data-subscription-state="demand_overflow"][data-data-state="last_known_absent"]')).toHaveText("한도 초과");
  }
  expect(leaseKeys.get("stream")).not.toBe(leaseKeys.get("orderbook-stream"));

  await page.goto("/trading/markets/watchlist", { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("button", { name: "SK하이닉스 구독 제거" })).toHaveCount(0);
  await page.getByRole("button", { name: "네이버 구독 제거" }).click();
  await expect.poll(() => posts).toEqual([["A005930"]]);
  await page.goto("/trading/markets", { waitUntil: "domcontentloaded" });
  await expect(row("035420")).toHaveCount(0);
  await expect(row("000660")).toHaveAttribute("data-desk-list-source", "watch_bot");
  expect(n13Network.deniedMutationRequests).toEqual([]);
  expect(n13Network.externalRequests).toBe(0);
});

test("RT3 WTS manual buy and sell reach the mock order endpoint during VI and market alerts", async ({ page, n13Network }) => {
  const submitted: string[] = [];
  await page.addInitScript(() => {
    localStorage.setItem("execution-broker-provider", "ls");
    localStorage.setItem("execution-account-profile", "prod");
  });
  await page.clock.setFixedTime(new Date("2026-09-04T01:00:00Z"));
  await page.route("**/api/auth/status", route => route.fulfill({ json: {
    authenticated: true, mode: "prod", hts_id: "fixture", cooldown_remaining: 0,
  } }));
  await page.route("**/api/execution/live-orders", route => route.fulfill({ json: { enabled: true } }));
  await page.route("**/api/markets/realtime/vi", route => route.fulfill({ json: {
    source: "fixture", active: [{ code: "005930", axis: "krx", active: true, kind: "static" }],
  } }));
  await page.route("**/api/markets/realtime/market-status", route => route.fulfill({ json: {
    source: "fixture", markets: [{ market: "kospi", axis: "krx", sidecar: "on", circuit: "on" }],
  } }));
  await page.route("**/api/account/info", route => route.fulfill({ json: {
    status: "success", data: { account_no: "1234567801", product_code: "01" },
  } }));
  await page.route("**/api/domestic-stock/order/account**", route => route.fulfill({ json: {
    status: "success", data: { deposit: { deposit: 1000000, total_eval: 1000000 }, holdings: [
      { stock_code: "005930", stock_name: "삼성전자", quantity: 10, avg_price: 70000, current_price: 70000 },
    ], holdings_count: 1 },
  } }));
  await page.route("**/api/**/buyable/**", route => route.fulfill({ json: {
    status: "success", data: { amount: 1000000, quantity: 10 },
  } }));
  const capability = (broker: string, action: string) => ({
    broker, action, broker_capabilities: brokerCapabilities(broker), profile: "prod", market: "kr", stock_code: "005930",
    supported_order_types: ["limit", "market"], routing_mode: "explicit_exchange",
    allowed_venues: ["KRX"], default_venue: "KRX", venue_order_types: { KRX: ["limit", "market"] },
    nxt_membership: "Listed", market_trading_date: "20260904", confirmation_scope_id: "synthetic",
    calendar_state: "KnownOpen", basis: "rule_projected", capability_revision: "synthetic",
  });
  await page.route("**/api/domestic-stock/order/capability?*", route => {
    const q = new URL(route.request().url()).searchParams;
    return route.fulfill({ json: capability(route.request().headers()["x-execution-broker"], q.get("action") ?? "BUY") });
  });
  await page.route("**/api/domestic-stock/order/preview", route => {
    const body = route.request().postDataJSON();
    return route.fulfill({ json: {
      capability: capability(route.request().headers()["x-execution-broker"], body.action),
      capability_revision: "synthetic", resolved_venue: "KRX", resolved_order_type_code: "00",
      resolved_order_type_label: "지정가", normalized_price: body.price, blocked: false,
    } });
  });
  await page.route("**/api/domestic-stock/order/execute", route => {
    expect(route.request().method()).toBe("POST");
    submitted.push(route.request().postDataJSON().action);
    return route.fulfill({ json: { status: "success", success: true, dry_run: true, data: { order_id: "fixture-only" } } });
  });

  await page.goto("/trading/markets", { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("status", { name: "시장 운영 경보" }).first()).toContainText("코스피 써킷브레이커");
  await expect(page.getByRole("status", { name: "시장 운영 경보" }).first()).toContainText("코스피 사이드카");
  await expect(page.getByText("정적 VI 발동", { exact: true }).first()).toBeVisible();
  await page.getByLabel("실전 주문 동의", { exact: false }).check();
  for (const [side, action] of [["매수", "BUY"], ["매도", "SELL"]]) {
    await page.getByRole("button", { name: side, exact: true }).click();
    await page.getByPlaceholder("호가를 클릭하거나 입력").fill("70000");
    await page.getByPlaceholder("주문 수량").fill("1");
    await page.getByRole("button", { name: "KRX", exact: true }).click();
    const submit = page.getByRole("button", { name: "주문 전송", exact: true });
    await expect(submit).toBeEnabled();
    await submit.click();
    const dialog = page.getByRole("dialog", { name: "신규 주문 확인" });
    await dialog.getByRole("button", { name: "확인 후 전송" }).click();
    await expect.poll(() => submitted.at(-1)).toBe(action);
  }
  expect(submitted).toEqual(["BUY", "SELL"]);
  expect(n13Network.externalRequests).toBe(0);
});
