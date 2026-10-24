import { installAuctionFixture } from "../support/n13-auction";
/**
 * N13 stage-1 표시 계층 회귀.
 *
 * 결론: stage된 두 flavor만 같은-origin 후보에서 열고 색/테마/호가 치수를 DOM
 * 실측으로 판정한다. 후보는 실행 시 고정한 Git tree와 source digest로 증명하고,
 * 저장 테마×OS 네 조합의 열린 menu/toast 및 진입 뒤 125% 배율을 측정한다.
 * 운영 서버 재사용, helper만 통과시키고 실제 config의 발행값 덮어쓰기를 가리는
 * 방식, 테스트에서 높이/행 style 변경, 빈 성공 API 만능 fixture는 실제 회귀를
 * 숨기므로 기각했다. 긴 U10 문구는 이미 렌더된 안내 node의
 * ResizeObserver 자극일 뿐 의미/피드 배선 완료 증거로 쓰지 않는다.
 */

import { unavailableTotals } from "../../../apps/open-trading-api/strategy_builder/frontend/src/lib/api/portfolio-contract";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import type { BrowserContext, Locator, Page, TestInfo } from "@playwright/test";
import { expect, test } from "../support/n13-offline";
import { assertMatchingSourceTrees, assertSourceSelection } from "../support/n13-source-proof.mjs";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const artifacts = process.env.N13_ARTIFACT_DIR ?? "/tmp/n13-step1-artifacts";
const repoRoot = path.resolve(__dirname, "../../..");
const tsxLoader = path.join(
  repoRoot,
  "apps/open-trading-api/strategy_builder/frontend/node_modules/tsx/dist/loader.mjs",
);

type Theme = "light" | "dark";

function saveArtifact(testInfo: TestInfo, name: string, value: unknown) {
  const directory = path.join(artifacts, "measurements");
  mkdirSync(directory, { recursive: true });
  writeFileSync(
    path.join(directory, `${testInfo.project.name}-${name}.json`),
    `${JSON.stringify(value, null, 2)}\n`,
  );
}

function importN13Config(
  overrides: Record<string, string> = {},
  omitted: string[] = [],
) {
  const env = { ...process.env, ...overrides };
  for (const name of omitted) delete env[name];
  const result = spawnSync(
    process.execPath,
    ["--import", tsxLoader, "--input-type=module", "-e", "await import('./playwright.n13.config.ts')"],
    { cwd: path.join(repoRoot, "tests/e2e"), env, encoding: "utf8" },
  );
  return {
    status: result.status,
    output: `${result.stdout ?? ""}${result.stderr ?? ""}`,
  };
}

async function seedLocalStorage(page: Page, values: Record<string, string>) {
  await page.addInitScript((entries) => {
    const marker = `__n13_seeded__:${Object.keys(entries).sort().join("|")}`;
    if (sessionStorage.getItem(marker) === "1") return;
    for (const [key, value] of Object.entries(entries)) localStorage.setItem(key, value);
    sessionStorage.setItem(marker, "1");
  }, values);
}

async function expectTheme(page: Page, theme: Theme) {
  await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
  await expect.poll(() => page.evaluate(() => getComputedStyle(document.documentElement).colorScheme)).toContain(theme);
}

async function toggleWorkspaceTheme(page: Page) {
  const toggle = page.locator(
    ".ds-board-topbar button.ds-btn--utility, .ds-desk-topbar button.ds-btn--utility",
  );
  await expect(toggle).toBeVisible();
  await toggle.click();
}

async function surfaceMetrics(locator: Locator) {
  return locator.evaluate((node) => {
    const style = getComputedStyle(node);
    return {
      backgroundColor: style.backgroundColor,
      backgroundImage: style.backgroundImage,
      borderColor: style.borderColor,
      color: style.color,
    };
  });
}

async function resolvedThemeTokens(locator: Locator) {
  return locator.evaluate((node) => {
    const probe = document.createElement("span");
    probe.style.backgroundColor = "var(--ds-surface)";
    probe.style.border = "1px solid var(--ds-hairline)";
    probe.style.color = "var(--ds-ink)";
    probe.style.textDecorationColor = "var(--ds-ink-muted)";
    probe.style.outlineColor = "var(--ds-success)";
    node.appendChild(probe);
    const style = getComputedStyle(probe);
    const result = {
      surface: style.backgroundColor,
      hairline: style.borderColor,
      ink: style.color,
      inkMuted: style.textDecorationColor,
      success: style.outlineColor,
    };
    probe.remove();
    return result;
  });
}

async function resolvedTokenColor(locator: Locator, token: "--ds-up" | "--ds-down" | "--ds-flat") {
  return locator.evaluate((node, cssToken) => {
    const probe = document.createElement("span");
    probe.style.color = `var(${cssToken})`;
    node.appendChild(probe);
    const color = getComputedStyle(probe).color;
    probe.remove();
    return color;
  }, token);
}

async function installPortfolioFixtures(page: Page, projectionBodies: unknown[]) {
  const metric=(amount:string|null)=>({amount,status:amount===null?"unavailable":"available",as_of:"2026-09-07T01:00:00Z",basis:"quantity_average;fixture_price_vector"});
  const percent=(value_pct:string|null)=>({value_pct,status:value_pct===null?"unavailable":"available",as_of:"2026-09-07T01:00:00Z",basis:"quantity_average;fixture_price_vector"});
  const holdings = [
    ["fixture-kr", "kr", "111111", "KRW 상승", "KRW", 2, 100, 120, 20],
    ["fixture-kr", "kr", "222222", "KRW 하락", "KRW", 2, 100, 80, -20],
    ["fixture-kr", "kr", "333333", "KRW 보합", "KRW", 2, 100, 100, 0],
    ["fixture-kr", "kr", "444444", "KRW 수량없음", "KRW", 0, 100, 0, null],
    ["fixture-us", "us", "AUP", "USD 상승", "USD", 2, 100, 120, 20],
    ["fixture-us", "us", "ADN", "USD 하락", "USD", 2, 100, 80, -20],
    ["fixture-us", "us", "AFL", "USD 보합", "USD", 2, 100, 100, 0],
    ["fixture-us", "us", "AUN", "USD 평단없음", "USD", 2, null, 0, null],
  ].map(([account_ref, market, symbol, name, currency, quantity, average, current, priceReturn]) => ({
    native:{purchase_amount:metric(average==null?null:String(Number(quantity)*Number(average))),display_purchase_amount:metric(average==null?null:String(Number(quantity)*Number(average))),evaluation_amount:metric(Number(current)>0?String(Number(current)*Number(quantity)):null),gross_profit_loss:metric(average==null||Number(current)<=0?null:String((Number(current)-Number(average))*Number(quantity))),gross_return_pct:percent(priceReturn==null?null:String(priceReturn))},
    quantity_decimal:String(quantity),average_price_decimal:average==null?null:String(average),broker_purchase_amount:null,
    broker: market === "kr" ? "fixture-kr" : "fixture-us",
    broker_label: market === "kr" ? "국장 무계좌 fixture" : "미장 무계좌 fixture",
    account_ref,
    market,
    symbol,
    name,
    exchange: market === "kr" ? "" : "NASD",
    currency,
    quantity,
    average_price: average,
    current_price: current,
    evaluation_amount: Number(current) * Number(quantity),
    profit_loss: average == null ? 0 : (Number(current) - Number(average)) * Number(quantity),
    unrealized_price_return_pct: priceReturn,
    return_unavailable: priceReturn == null ? "평단 또는 현재가 없음" : "",
  }));
  const dto = {
    schema_version: 3,
 holding_generation:"a".repeat(64),valuation_generation:"b".repeat(64),native_currency_totals:unavailableTotals(),performance_state:{status:"unavailable",reason:"coverage_unverified",logical_date:"2026-09-07",expected_accounts:2,complete_accounts:0,unrecorded_accounts:2,recorded_points:0},
    as_of: "2026-09-07T01:00:00Z",
    next_refresh_at: "2026-09-07T01:01:00Z",
    stale: false,
    holdings,
    valuations: [
      { native_currency_totals:unavailableTotals(),broker: "fixture-kr", broker_label: "국장 무계좌 fixture", account_ref: "fixture-kr", nav_krw: 1_000_000, status: "complete", holding_count: 4, return_adjustment: "adjusted" },
      { native_currency_totals:unavailableTotals(),broker: "fixture-us", broker_label: "미장 무계좌 fixture", account_ref: "fixture-us", nav_krw: 2_000_000, status: "complete", holding_count: 4, return_adjustment: "unadjusted" },
    ],
    twr: [{ broker: "fixture-kr", account_ref: "fixture-kr", points: [
      { date: "2026-09-06", daily_return_pct: null, cumulative_return_pct: 0, status: "unavailable", adjusted: true, reason: "no_prior_snapshot" },
      { date: "2026-09-07", daily_return_pct: 1, cumulative_return_pct: 1, status: "available", adjusted: true, reason: "" },
    ] }],
    period_returns_pct: { one_day: 1, one_month: null, ytd: null, all: 1 },
    broker_errors: [],
  };
  const afterCost: Record<string, string | null> = {
    "111111": "-2.500000",
    "222222": "-21.000000",
    "333333": "0.000000",
    "444444": null,
    AUP: "18.000000",
    ADN: "-22.000000",
    AFL: "0.000000",
    AUN: null,
  };

  await page.route("**/api/portfolio/**", async (route) => {
    const url = new URL(route.request().url());
    if (url.pathname.endsWith("/public-performance")) {
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ schema_version: 2, as_of_date: "2026-09-07", status: "available", curve: [{ date: "2026-09-06", cumulative_return_pct: 0 }, { date: "2026-09-07", cumulative_return_pct: 1 }], period_returns_pct: dto.period_returns_pct }) });
    }
    if (url.pathname.endsWith("/snapshots") || url.pathname.endsWith("/overview") || url.pathname.endsWith("/performance")) {
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", tr_id: "N13-OFFLINE", data: dto, warnings: [] }) });
    }
    if (url.pathname.endsWith("/projection")) {
      const body = route.request().postDataJSON() as { accounts: Array<{ account_ref: string; prices: Array<{ market: string; symbol: string; price: string }> }> };
      projectionBodies.push(body);
      expect(body.accounts.every(account=>account.prices.every((price) => Number.isFinite(Number(price.price)) && Number(price.price) > 0))).toBeTruthy();
      const accountHoldings = holdings;
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", data: {
        schema_version:2,holding_generation:dto.holding_generation,valuation_generation:"c".repeat(64),venue_axis:"UN",valuation_basis:"server_display_price_vector",next_revaluation_at:null,recalc_identity:"n13-fixture-revaluation",native_currency_totals:unavailableTotals(),account_valuations:dto.valuations.map(v=>({account_ref:v.account_ref,broker:v.broker,native_currency_totals:v.native_currency_totals})),
        calculated_at: "2026-09-07T01:00:01Z",
        projection_as_of: "2026-09-07T01:00:01Z",
        pricing_revision: "n13-pricing-fixture",
        projections: accountHoldings.map((holding) => ({
 account_ref:holding.account_ref,broker:holding.broker,native:holding.native,liquidation_cost:metric(afterCost[String(holding.symbol)]==null?null:String(Number(holding.native.gross_profit_loss.amount)-Number(holding.native.purchase_amount.amount)*Number(afterCost[String(holding.symbol)])/100)),
 quoted_at:"2026-09-07T01:00:00Z",observed_at:"2026-09-07T01:00:01Z",price_date:holding.market==="kr"?"2026-09-07":"2026-09-06",source:"feed_snapshot",axis:holding.market==="kr"?"UN":"regular",day_change_direction:holding.unrealized_price_return_pct==null?"unknown":Number(holding.unrealized_price_return_pct)>0?"up":Number(holding.unrealized_price_return_pct)<0?"down":"flat",applied_venue:"",missing_venue:"",assumption_kind:holding.symbol==="111111"?"conservative_max":"",missing_venue_reason:"",
          market: holding.market,
          symbol: holding.symbol,
          projection_price: String(holding.current_price),
          currency: holding.currency,
          projected_after_cost_return_pct: afterCost[String(holding.symbol)],
          status: afterCost[String(holding.symbol)] == null ? "unavailable" : "available",
          reason: afterCost[String(holding.symbol)] == null ? "평단 또는 현재가 없음" : "",
          conservative_venue_assumption: holding.symbol === "111111",
          components: [],
        })),
      }, warnings: [] }) });
    }
    return route.fulfill({ status: 599, contentType: "application/json", body: JSON.stringify({ error: `unowned portfolio fixture ${url.pathname}` }) });
  });
  await page.route("**/api/markets/realtime/stream?*", async (route) => {
    const url = new URL(route.request().url());
    const isKr = url.searchParams.has("market");
    const frames = (url.searchParams.get("codes") ?? "").split(",").filter(Boolean).map((code) => {
      const holding = holdings.find((item) => item.symbol === code)!;
      return {
        code,
        feed_mode: isKr ? "unified" : "unified",
        session_code: isKr ? undefined : "regular",
        price: holding.current_price,
        change: 0,
        change_pct: 0,
        trade_volume: 1,
        acc_volume: 10,
        trade_time: "100000",
        recv_ts: 1_788_753_600_000,
        present: Number(holding.current_price) > 0,
      };
    });
    return route.fulfill({ status: 200, contentType: "text/event-stream", body: frames.map((frame) => `data: ${JSON.stringify(frame)}\n\n`).join("") });
  });
  return dto;
}

async function expectPortfolioTone(page: Page, symbol: string, token: "--ds-up" | "--ds-down" | "--ds-flat") {
  const row = page.locator("tbody tr").filter({ hasText: symbol });
  await expect(row).toBeVisible();
  const expected = await resolvedTokenColor(row, token);
  for (const index of [4, 6, 7, 8]) await expect(row.locator("td").nth(index)).toHaveCSS("color", expected);
  await expect(row.locator("td").nth(5)).not.toHaveClass(/\bds-(up|down|flat)\b/);
}

async function orderbookMeasurement(page: Page) {
  const box = page.locator(".ds-rsz--content-minimum").first();
  await expect(box).toBeVisible();
  await expect(box.locator(".ds-ob-table tbody tr")).toHaveCount(21);
  await expect(box.locator(".ds-ob-price")).toHaveCount(20);
  await expect(box.locator(".ds-ob-qty-num")).toHaveCount(20);
  await expect(box.locator(".ds-ob-total")).toBeVisible();
  await expect(box.locator(".ds-rsz-handle")).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
  await expect.poll(() => box.evaluate((node) => node.scrollHeight - node.clientHeight)).toBeLessThanOrEqual(1);
  const measured = await box.evaluate((node) => {
    const body = node.querySelector<HTMLElement>(".ds-rsz-body")!;
    const content = node.querySelector<HTMLElement>(".ds-rsz-content")!;
    const rows = [...node.querySelectorAll<HTMLElement>(".ds-ob-table tbody tr")];
    const bodyRect = body.getBoundingClientRect();
    const boxRect = node.getBoundingClientRect();
    const handleRect = node.querySelector<HTMLElement>(".ds-rsz-handle")!.getBoundingClientRect();
    const parent = node.parentElement as HTMLElement;
    return {
      preferred: Number(node.getAttribute("data-desk-preferred-height")),
      applied: Number(node.getAttribute("data-desk-applied-height")),
      contentHeight: content.getBoundingClientRect().height,
      bodyDelta: body.scrollHeight - body.clientHeight,
      boxBottom: boxRect.bottom,
      handleTop: handleRect.top,
      handleBottom: handleRect.bottom,
      handleBottomGap: boxRect.bottom - handleRect.bottom,
      railOverflowY: getComputedStyle(parent).overflowY,
      rows: rows.map((row) => {
        const rect = row.getBoundingClientRect();
        return { top: rect.top, bottom: rect.bottom, height: rect.height, visibleInBody: rect.top >= bodyRect.top - 1 && rect.bottom <= bodyRect.bottom + 1 };
      }),
      devicePixelRatio,
      visualScale: window.visualViewport?.scale ?? 1,
      layoutViewport: {
        documentWidth: document.documentElement.clientWidth,
        innerWidth: window.innerWidth,
      },
      visualViewport: window.visualViewport ? {
        width: window.visualViewport.width,
        height: window.visualViewport.height,
        scale: window.visualViewport.scale,
      } : null,
    };
  });
  expect(measured.applied).toBeGreaterThanOrEqual(Math.ceil(measured.contentHeight + 12) - 1);
  expect(measured.bodyDelta).toBeLessThanOrEqual(1);
  expect(Math.abs(measured.handleBottomGap)).toBeLessThanOrEqual(1);
  expect(measured.rows.every((row) => row.visibleInBody)).toBeTruthy();
  expect(["auto", "scroll"]).toContain(measured.railOverflowY);
  return measured;
}

async function openDesk(page: Page, market: "kr" | "us") {
  if (market === "kr") await installAuctionFixture(page, "opening_auction");
  const suffix = market === "kr" ? "/trading/markets" : "/trading/markets/overseas-stock";
  await page.goto(`${gateway}${suffix}`, { waitUntil: "domcontentloaded" });
  await expect(page.getByTestId("market-desk")).toHaveAttribute("data-market", market);
}

test("후보 manifest가 기준 HEAD와 세 실제 Next build를 식별한다", async ({ page }, testInfo) => {
  const response = await page.goto(`${gateway}/__n13/candidate`, { waitUntil: "domcontentloaded" });
  expect(response?.status()).toBe(200);
  const manifest = JSON.parse(await page.locator("body").innerText());
  const expectedHead = process.env.N13_EXPECTED_HEAD ?? "";
  const expectedTree = process.env.N13_EXPECTED_TREE ?? "";
  const sourcePhase = process.env.N13_SOURCE_PHASE ?? "";
  expect(manifest).toMatchObject({
    ready: true,
    baseline_head: "fb678b006365f4a8fa042840f5e0fd3148e218ad",
    head: expectedHead,
    source: {
      phase: sourcePhase,
      expected_head: expectedHead,
      expected_tree: expectedTree,
      verified_head: expectedHead,
      verified_tree: expectedTree,
      proof_path: "candidate-source-proof.json",
    },
  });
  expect(assertSourceSelection(repoRoot, sourcePhase, expectedHead, expectedTree)).toEqual({
    phase: sourcePhase,
    head: expectedHead,
    tree: expectedTree,
  });
  expect(() => assertSourceSelection(repoRoot, sourcePhase, "0".repeat(40), expectedTree)).toThrow(/HEAD drift/);
  expect(() => assertSourceSelection(repoRoot, sourcePhase, expectedHead, "0".repeat(40))).toThrow(/tree drift/);
  const configHeadNegative = importN13Config({ N13_EXPECTED_HEAD: "0".repeat(40) });
  expect(configHeadNegative.status).not.toBe(0);
  expect(configHeadNegative.output).toMatch(/HEAD drift/);
  const configTreeNegative = importN13Config({ N13_EXPECTED_TREE: "0".repeat(40) });
  expect(configTreeNegative.status).not.toBe(0);
  expect(configTreeNegative.output).toMatch(/tree drift/);
  for (const required of ["N13_SOURCE_PHASE", "N13_EXPECTED_HEAD", "N13_EXPECTED_TREE"]) {
    const missing = importN13Config({}, [required]);
    expect(missing.status).not.toBe(0);
    expect(missing.output).toContain(`${required}를 발행자가 명시해야 합니다`);
  }
  expect(manifest.staged_diff_sha256).toMatch(/^[a-f0-9]{64}$/);
  const proofBytes = readFileSync(path.join(artifacts, manifest.source.proof_path));
  expect(createHash("sha256").update(proofBytes).digest("hex")).toBe(manifest.source.proof_sha256);
  for (const name of ["workspace", "watch_live"] as const) {
    expect(manifest.builds[name]).toMatch(/^[A-Za-z0-9_-]+$/);
    expect(manifest.build_inputs[name]).toMatchObject({
      build_id: manifest.builds[name],
      source_digest_sha256: manifest.source.flavors[name].digest_sha256,
    });
    expect(manifest.build_inputs[name].environment_sha256).toMatch(/^[a-f0-9]{64}$/);
  }

  const snapshotRoot = path.join(artifacts, "candidate/source-snapshot");
  const workspaceRoot = path.join(artifacts, "candidate/workspace");
  const workspaceRoots = manifest.source.flavors.workspace.roots as string[];
  assertMatchingSourceTrees(snapshotRoot, workspaceRoot, workspaceRoots);
  const mutationTarget = path.join(workspaceRoot, "apps/open-trading-api/frontend-shared/src/design/tokens.css");
  const original = readFileSync(mutationTarget);
  try {
    writeFileSync(mutationTarget, Buffer.concat([original, Buffer.from("\n/* N13 negative control */\n")]));
    expect(() => assertMatchingSourceTrees(snapshotRoot, workspaceRoot, workspaceRoots)).toThrow(/candidate source drift/);
  } finally {
    writeFileSync(mutationTarget, original);
  }
  assertMatchingSourceTrees(snapshotRoot, workspaceRoot, workspaceRoots);
  saveArtifact(testInfo, "candidate-manifest", manifest);
});

test("U2/U3 KRW·USD 네 열은 표시 의미와 정확한 제세금 라벨을 따른다", async ({ page }, testInfo) => {
  test.setTimeout(90_000);
  const projectionBodies: unknown[] = [];
  const dto = await installPortfolioFixtures(page, projectionBodies);
  await seedLocalStorage(page, { "ds-theme": "dark" });
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto(`${gateway}/trading/portfolio`, { waitUntil: "domcontentloaded" });
  await expect(page.getByTestId("portfolio-holdings-table").locator("thead th")).toHaveText([
    "증권사", "종목", "수량", "평균매입가", "현재가", "매입가액", "평가액", "평가손익", "수익률",
  ]);
  await expect(page.getByRole("checkbox", { name: "제세금 반영", exact: true })).toBeVisible();
  await expect(page.getByText("미실현 수익률에 제세금 반영", { exact: true })).toHaveCount(0);
  await expectPortfolioTone(page, "111111", "--ds-up");
  await expectPortfolioTone(page, "222222", "--ds-down");
  await expectPortfolioTone(page, "333333", "--ds-flat");
  await expectPortfolioTone(page, "AUP", "--ds-up");
  await expectPortfolioTone(page, "ADN", "--ds-down");
  await expectPortfolioTone(page, "AFL", "--ds-flat");
  for (const symbol of ["444444", "AUN"]) {
    const cells = page.locator("tbody tr").filter({ hasText: symbol }).locator("td");
    for (const index of [4, 5, 6, 7, 8]) await expect(cells.nth(index)).not.toHaveClass(/\bds-(up|down|flat)\b/);
    await expect(cells.nth(5)).toContainText(symbol==="444444"?"0원":"—");
  }
  const krwPurchaseRow = page.locator("tbody tr").filter({ hasText: "111111" });
  await expect(krwPurchaseRow.locator("td").nth(5)).toContainText("200원");
  await expect(krwPurchaseRow.locator("td").nth(6)).toContainText("240원");
  const usdPurchaseRow = page.locator("tbody tr").filter({ hasText: "AUP" });
  await expect(usdPurchaseRow.locator("td").nth(5)).toContainText("200.00 USD");
  await expect(usdPurchaseRow.locator("td").nth(6)).toContainText("240.00 USD");
  await expect(page.getByTestId("portfolio-native-KRW")).toContainText("—");
  await expect(page.getByTestId("portfolio-native-KRW")).not.toContainText("1,000,000");
  await expect(page.getByTestId("portfolio-twr-chart")).toBeVisible();
  await expect.poll(() => projectionBodies.length).toBeGreaterThanOrEqual(1);

  const beforeAfterCost = projectionBodies.length;
  await page.getByRole("checkbox", { name: "제세금 반영", exact: true }).check();
  await expect.poll(() => projectionBodies.length).toBeGreaterThan(beforeAfterCost);
  const reversal = page.locator("tbody tr").filter({ hasText: "111111" });
  const up = await resolvedTokenColor(reversal, "--ds-up");
  const down = await resolvedTokenColor(reversal, "--ds-down");
  for (const index of [4, 6]) await expect(reversal.locator("td").nth(index)).toHaveCSS("color", up);
  await expect(reversal.locator("td").nth(7)).not.toHaveClass(/\bds-(up|down|flat)\b/);
  await expect(reversal.locator("td").nth(8)).toHaveCSS("color", down);
  await expect(reversal.locator("td").nth(8)).toContainText("-5원");
  await expect(reversal.locator("td").nth(5)).not.toHaveClass(/\bds-(up|down|flat)\b/);
  await expect(reversal.locator("td").nth(9)).toHaveCSS("color", down);
  await expect(reversal.locator("td").nth(9)).toContainText("-2.50%");
  expect(dto.valuations.map((item) => item.nav_krw)).toEqual([1_000_000, 2_000_000]);

  await page.screenshot({ path: path.join(artifacts, `n13-u2-${testInfo.project.name}-dark-after-cost.png`), fullPage: false });
  await toggleWorkspaceTheme(page);
  await expectTheme(page, "light");
  await expect(reversal.locator("td").nth(9)).toHaveCSS("color", await resolvedTokenColor(reversal, "--ds-down"));
  saveArtifact(testInfo, "portfolio-projection-bodies", projectionBodies);
});

test("U5 빌더의 hero·YAML·조건 패널과 열린 menu·toast가 저장 테마×OS 행렬을 따른다", async ({ page, context, isMobile }, testInfo) => {
  test.setTimeout(180_000);
  await page.close();
  const hydrationErrors: string[] = [];
  const matrix = isMobile
    ? [["dark", "light"]] as const
    : [["dark", "light"], ["dark", "dark"], ["light", "light"], ["light", "dark"]] as const;
  const measurements: Record<string, unknown> = {};

  for (const [theme, osTheme] of matrix) {
    const probe = await context.newPage();
    probe.on("console", (message) => { if (message.type() === "error" && /hydrat/i.test(message.text())) hydrationErrors.push(message.text()); });
    probe.on("pageerror", (error) => { if (/hydrat/i.test(error.message)) hydrationErrors.push(error.message); });
    await probe.emulateMedia({ colorScheme: osTheme });
    await probe.addInitScript((storedTheme) => localStorage.setItem("ds-theme", storedTheme), theme);
    await probe.goto(`${gateway}/trading/builder`, { waitUntil: "networkidle" });
    await expectTheme(probe, theme);
    await probe.getByRole("button", { name: "새 전략", exact: true }).click();
    await probe.getByRole("button", { name: /단순 이동평균/ }).first().click();
    await probe.getByRole("tab", { name: /진입 조건/ }).click();
    await probe.getByRole("button", { name: "빠른 추가 패널 토글" }).click();
    await probe.getByRole("button", { name: isMobile ? "전략 파일(YAML) 보기" : /^YAML (펼치기|접기)$/ }).click();

    const hero = probe.getByTestId("builder-theme-hero");
    const yaml = probe.getByTestId("builder-yaml-surface");
    const condition = probe.getByTestId("builder-condition-surface");
    const surfaces: Record<string, unknown> = {};
    for (const [name, surface] of [["hero", hero], ["yaml", yaml], ["condition", condition]] as const) {
      await expect(surface).toBeVisible();
      const metrics = await surfaceMetrics(surface);
      expect(metrics.color).not.toBe("rgba(0, 0, 0, 0)");
      expect(metrics.borderColor).not.toBe("rgba(0, 0, 0, 0)");
      if (theme === "dark") expect(metrics.backgroundColor).not.toBe("rgb(255, 255, 255)");
      surfaces[name] = metrics;
    }
    expect((await surfaceMetrics(hero)).backgroundImage).not.toContain("255, 255, 255");

    const strategyName = `N13 ${theme} ${osTheme} ${Date.now().toString(36)}`;
    await probe.getByRole("tab", { name: /전략 정보/ }).click();
    await probe.getByLabel("전략 이름 *").fill(strategyName);
    await probe.getByRole("button", { name: "저장", exact: true }).click();
    const toastText = probe.getByText(`"${strategyName}" 전략이 저장되었습니다.`, { exact: true });
    await expect(toastText).toBeVisible();
    const toast = toastText.locator("..");
    const tokens = await resolvedThemeTokens(toast);
    const toastSurface = await surfaceMetrics(toast);
    const toastTextColor = await toast.locator("p").evaluate((node) => getComputedStyle(node).color);
    const closeColor = await toast.getByRole("button", { name: "알림 닫기" }).evaluate((node) => getComputedStyle(node).color);
    const iconMetrics = await surfaceMetrics(toast.locator("div").first());
    await expect(probe.getByTestId("ds-toast-container")).toHaveAttribute("data-theme", theme);
    expect(toastSurface.backgroundColor).toBe(tokens.surface);
    expect(toastSurface.borderColor).toBe(tokens.hairline);
    expect(toastTextColor).toBe(tokens.ink);
    expect(closeColor).toBe(tokens.inkMuted);
    expect(iconMetrics.backgroundColor).toBe(tokens.success);
    expect(iconMetrics.color).toBe(tokens.surface);

    let popover: unknown = null;
    if (!isMobile) {
      const entry = probe.locator("aside").getByText(strategyName, { exact: true }).last();
      await expect(entry).toBeVisible();
      await entry.locator("../../..").locator("button").last().click();
      const menu = probe.getByRole("button", { name: "삭제", exact: true }).locator("..");
      await expect(menu).toBeVisible();
      popover = await surfaceMetrics(menu);
      expect(popover.backgroundColor).toBe(tokens.surface);
      expect(popover.borderColor).toBe(tokens.hairline);
      expect(popover.color).toBe(tokens.ink);
    }
    await probe.screenshot({ path: path.join(artifacts, `n13-u5-${testInfo.project.name}-${theme}-os-${osTheme}.png`), fullPage: false });
    measurements[`${theme}-os-${osTheme}`] = { surfaces, toast: toastSurface, toastTextColor, closeColor, iconMetrics, tokens, popover };
    await probe.close();
  }

  if (!isMobile) {
    for (const theme of ["light", "dark"] as const) {
      const osLight = measurements[`${theme}-os-light`] as Record<string, unknown>;
      const osDark = measurements[`${theme}-os-dark`] as Record<string, unknown>;
      for (const key of ["toast", "toastTextColor", "closeColor", "iconMetrics", "tokens", "popover"]) {
        expect(osDark[key], `${theme} 저장 테마의 ${key}는 OS와 무관해야 한다`).toEqual(osLight[key]);
      }
    }
  }
  expect(hydrationErrors).toEqual([]);
  saveArtifact(testInfo, "builder-theme-surfaces", { matrix: measurements, hydrationErrors });
});

test("U6 get-only·set-only·전체 Storage 차단에도 현재 문서와 미인증 UI가 유지된다", async ({ page, context, isMobile }, testInfo) => {
  test.setTimeout(120_000);
  await page.close();
  const results: Array<{ mode: string; app: string; theme: string; unauthenticated: boolean }> = [];
  const modes = isMobile ? ["all"] : ["get", "set", "all"];
  for (const mode of modes) {
    await context.addInitScript((failureMode) => {
      const originalGet = Storage.prototype.getItem;
      const originalSet = Storage.prototype.setItem;
      const originalRemove = Storage.prototype.removeItem;
      Object.defineProperties(Storage.prototype, {
        getItem: { configurable: true, value(this: Storage, key: string) {
          if (this === localStorage && (failureMode === "all" || (failureMode === "get" && key === "ds-theme"))) throw new DOMException("N13 get blocked", "SecurityError");
          return originalGet.call(this, key);
        } },
        setItem: { configurable: true, value(this: Storage, key: string, value: string) {
          if (this === localStorage && (failureMode === "all" || (failureMode === "set" && key === "ds-theme"))) throw new DOMException("N13 set blocked", "QuotaExceededError");
          return originalSet.call(this, key, value);
        } },
        removeItem: { configurable: true, value(this: Storage, key: string) {
          if (this === localStorage && failureMode === "all") throw new DOMException("N13 remove blocked", "SecurityError");
          return originalRemove.call(this, key);
        } },
      });
    }, mode);

    const builder = await context.newPage();
    if (mode === "all") await builder.route("**/api/auth/status", (route) => route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ error: "auth unavailable" }) }));
    await builder.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await expectTheme(builder, "light");
    if (!isMobile) {
      await toggleWorkspaceTheme(builder);
      await expectTheme(builder, "dark");
    }
    await builder.getByRole("button", { name: "설정", exact: true }).click();
    const builderDialog = builder.getByRole("dialog", { name: "데스크 설정" });
    await expect(builderDialog).toBeVisible();
    await expect(builderDialog.getByText("미인증", { exact: true })).toBeVisible();
    if (isMobile) {
      await builderDialog.getByRole("button", { name: "설정 닫기" }).last().click();
      await builder.goto(`${gateway}/trading/builder`, { waitUntil: "domcontentloaded" });
      await expectTheme(builder, "light");
      await toggleWorkspaceTheme(builder);
      await expectTheme(builder, "dark");
    }
    results.push({ mode, app: "workspace", theme: "dark", unauthenticated: true });
    await builder.close();

  }
  saveArtifact(testInfo, "storage-failures", results);
});

test("U6 watch-live flavor는 저장 dark로 열리고 잡 조작 없이 토글된다", async ({ page }, testInfo) => {
  await seedLocalStorage(page, { "ds-theme": "dark" });
  await page.goto(`${gateway}/watch-live`, { waitUntil: "domcontentloaded" });
  await expect(page).toHaveURL(/\/watch-live\/watch-bot$/);
  await expectTheme(page, "dark");
  await expect(page.locator(".ds-topbar-title")).toContainText("워치봇");
  await toggleWorkspaceTheme(page);
  await expectTheme(page, "light");
  saveArtifact(testInfo, "watch-live-smoke", { url: page.url(), jobMutation: false, theme: "light" });
});

test("U4 데스크톱 호가는 저장 높이·테마·시장·viewport·DPR·확대 행렬에서 내부 스크롤이 없다", async ({ page, context, isMobile, browserName }, testInfo) => {
  test.setTimeout(180_000);
  if (isMobile) {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await expect(page.getByTestId("market-desk")).toHaveAttribute("data-mobile-screen", "home");
    return;
  }
  await page.close();
  const rows: unknown[] = [];
  const themes: Theme[] = ["light", "dark"];
  const markets: Array<"kr" | "us"> = ["kr", "us"];
  const savedHeights = [200, 420, 600];
  let caseIndex = 0;
  for (const theme of themes) {
    for (const market of markets) {
      for (const savedHeight of savedHeights) {
        const probe = await context.newPage();
        const viewportWidth = [1440, 1180, 901][caseIndex % 3];
        if (browserName === "chromium" && caseIndex === 1) {
          const cdp = await context.newCDPSession(probe);
          await cdp.send("Emulation.setDeviceMetricsOverride", { width: viewportWidth, height: 1000, deviceScaleFactor: 2, mobile: false });
        } else {
          await probe.setViewportSize({ width: viewportWidth, height: 1000 });
        }
        await seedLocalStorage(probe, {
          "ds-theme": theme,
          [`ds-rsz:ds:${market}:rail-orderbook`]: String(savedHeight),
        });
        await openDesk(probe, market);
        const expectedVisualScale = browserName === "chromium" && caseIndex === 2 ? 1.25 : 1;
        if (expectedVisualScale === 1.25) {
          const cdp = await context.newCDPSession(probe);
          await cdp.send("Emulation.setPageScaleFactor", { pageScaleFactor: expectedVisualScale });
          await expect.poll(() => probe.evaluate(() => window.visualViewport?.scale ?? 1)).toBe(expectedVisualScale);
        }
        await expectTheme(probe, theme);
        const measurement = await orderbookMeasurement(probe);
        expect(measurement.preferred).toBe(savedHeight);
        expect(measurement.visualScale).toBeCloseTo(expectedVisualScale, 5);
        rows.push({ theme, market, savedHeight, viewportWidth, expectedVisualScale, ...measurement });
        if (savedHeight === 420) await probe.screenshot({ path: path.join(artifacts, `n13-u4-${theme}-${market}-${viewportWidth}.png`), fullPage: false });
        await probe.close();
        caseIndex += 1;
      }
    }
  }
  saveArtifact(testInfo, "orderbook-desktop-matrix", rows);
});

test("U4 module cache·drag/reset·저장 차단과 긴 안내 증감은 선호/적용 높이를 분리한다", async ({ page, context, isMobile }, testInfo) => {
  test.setTimeout(120_000);
  if (isMobile) {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    return;
  }
  // This case exercises pointer/storage behaviour; keep the actual separator
  // inside the viewport. The preceding geometry matrix covers short viewports.
  await page.setViewportSize({ width: 1440, height: 1600 });
  await seedLocalStorage(page, { "ds-rsz:ds:kr:rail-orderbook": "200", "ds-rsz:ds:us:rail-orderbook": "600" });
  await openDesk(page, "kr");
  const box = page.locator(".ds-rsz--content-minimum").first();
  const handle = box.locator(".ds-rsz-handle");
  const initial = await orderbookMeasurement(page);
  await handle.scrollIntoViewIfNeeded();
  await expect(handle).toBeInViewport({ ratio: 1 });
  const handleRect = await handle.boundingBox();
  expect(handleRect).not.toBeNull();
  if (handleRect) {
    await page.mouse.move(handleRect.x + handleRect.width / 2, handleRect.y + handleRect.height / 2);
    await page.mouse.down();
    await page.mouse.move(handleRect.x + handleRect.width / 2, handleRect.y + handleRect.height / 2 + 80, { steps: 8 });
    await page.mouse.up();
  }
  const draggedPreferred = Number(await box.getAttribute("data-desk-preferred-height"));
  expect(draggedPreferred).toBeGreaterThan(initial.preferred);
  const dragged = await orderbookMeasurement(page);
  expect(dragged.handleTop - initial.handleTop).toBeGreaterThanOrEqual(79);
  await expect.poll(() => page.evaluate(() => localStorage.getItem("ds-rsz:ds:kr:rail-orderbook"))).toBe(String(draggedPreferred));
  await page.getByRole("link", { name: "미장으로", exact: true }).click();
  await expect(page.getByTestId("market-desk")).toHaveAttribute("data-market", "us");
  await expect(page.locator(".ds-rsz--content-minimum").first()).toHaveAttribute("data-desk-preferred-height", "600");
  const usReentry = await orderbookMeasurement(page);
  await page.getByRole("link", { name: "국장으로", exact: true }).click();
  await expect(page.getByTestId("market-desk")).toHaveAttribute("data-market", "kr");
  await expect(box).toHaveAttribute("data-desk-preferred-height", String(draggedPreferred));
  const krReentry = await orderbookMeasurement(page);
  await handle.dblclick();
  await expect(box).toHaveAttribute("data-desk-preferred-height", "360");
  const reset = await orderbookMeasurement(page);
  await expect.poll(() => page.evaluate(() => localStorage.getItem("ds-rsz:ds:kr:rail-orderbook"))).toBeNull();

  const blocked = await context.newPage();
  await blocked.setViewportSize({ width: 1440, height: 1600 });
  await blocked.addInitScript(() => {
    localStorage.setItem("ds-rsz:ds:kr:rail-orderbook", "200");
    const original = Storage.prototype.setItem;
    Storage.prototype.setItem = function (key: string, value: string) {
      if (this === localStorage && key === "ds-rsz:ds:kr:rail-orderbook") throw new DOMException("N13 height write blocked", "QuotaExceededError");
      return original.call(this, key, value);
    };
  });
  await openDesk(blocked, "kr");
  const blockedBox = blocked.locator(".ds-rsz--content-minimum").first();
  const blockedHandle = blockedBox.locator(".ds-rsz-handle");
  await orderbookMeasurement(blocked);
  await blockedHandle.scrollIntoViewIfNeeded();
  const blockedHandleRect = await blockedHandle.boundingBox();
  expect(blockedHandleRect).not.toBeNull();
  if (blockedHandleRect) {
    await blocked.mouse.move(blockedHandleRect.x + 10, blockedHandleRect.y + 5);
    await blocked.mouse.down();
    await blocked.mouse.move(blockedHandleRect.x + 10, blockedHandleRect.y + 85, { steps: 8 });
    await blocked.mouse.up();
  }
  expect(Number(await blockedBox.getAttribute("data-desk-preferred-height"))).toBeGreaterThan(200);
  const blockedMeasurement = await orderbookMeasurement(blocked);
  await expect.poll(() => blocked.evaluate(() => localStorage.getItem("ds-rsz:ds:kr:rail-orderbook"))).toBe("200");
  await blocked.close();

  const longNote = await context.newPage();
  await longNote.addInitScript(() => {
    localStorage.setItem("ds-rsz:ds:kr:rail-orderbook", "600");
    const fixed = Date.parse("2026-09-07T06:35:00Z");
    const RealDate = Date;
    class FixedDate extends RealDate {
      constructor(...args: ConstructorParameters<typeof Date>) { super(...(args.length ? args : [fixed])); }
      static now() { return fixed; }
    }
    window.Date = FixedDate as DateConstructor;
  });
  await openDesk(longNote, "kr");
  const longBox = longNote.locator(".ds-rsz--content-minimum").first();
  const note = longBox.locator(".ds-ob-note").first();
  await expect(note).toBeVisible();
  const originalNote = await note.textContent();
  await expect(longBox).toHaveAttribute("data-desk-preferred-height", "600");
  await note.evaluate((node) => { node.textContent = "시가·종가 예상체결 안내 — 테스트 자극 전용 · ".repeat(100); });
  await expect.poll(async () => Number(await longBox.getAttribute("data-desk-applied-height"))).toBeGreaterThan(600);
  const expanded = Number(await longBox.getAttribute("data-desk-applied-height"));
  const expandedMeasurement = await orderbookMeasurement(longNote);
  await note.evaluate((node, text) => { node.textContent = text; }, originalNote ?? "주문 접수 제한 구간");
  await expect.poll(async () => Number(await longBox.getAttribute("data-desk-applied-height"))).toBe(600);
  const restoredMeasurement = await orderbookMeasurement(longNote);
  saveArtifact(testInfo, "orderbook-interactions", {
    initial,
    draggedPreferred,
    dragged,
    usReentry,
    krReentry,
    reset,
    blockedStored: 200,
    blockedMeasurement,
    longNoteExpanded: expanded,
    expandedMeasurement,
    longNoteRestored: 600,
    restoredMeasurement,
  });
  await longNote.close();
});

test("U4 모바일 900/899·Pixel7은 32px 20행·disabled resize·시장별 저장키·바깥 스크롤을 보존한다", async ({ page, isMobile }, testInfo) => {
  if (!isMobile) {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await expect(page.getByTestId("market-desk")).not.toHaveAttribute("data-mobile-screen", "home");
    return;
  }
  await seedLocalStorage(page, { "ds-rsz:ds:kr:rail-orderbook": "200", "ds-rsz:ds:us:rail-orderbook": "600" });
  await page.setViewportSize({ width: 900, height: 839 });
  await openDesk(page, "kr");
  await expect(page.getByTestId("market-desk")).toHaveAttribute("data-mobile-screen", "home");
  await page.setViewportSize({ width: 901, height: 839 });
  await expect(page.getByTestId("market-desk")).not.toHaveAttribute("data-mobile-screen", "home");
  await page.setViewportSize({ width: 899, height: 839 });
  await expect(page.getByTestId("market-desk")).toHaveAttribute("data-mobile-screen", "home");
  await page.setViewportSize({ width: 412, height: 839 });
  await page.locator("button[data-desk-symbol]").first().click();
  const rows = page.locator(".ds-desk-mobile-tab-content .ds-ob-table tbody tr");
  await expect(rows).toHaveCount(21);
  await expect(page.locator(".ds-rsz")).toHaveCount(0);
  const heights = await rows.evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().height));
  expect(heights.filter((_, index) => index !== 10).every((height) => Math.abs(height - 32) <= 1)).toBeTruthy();
  await expect(page.locator(".ds-desk-mobile-symbol-scroll")).toHaveCSS("overflow-y", "auto");
  await openDesk(page, "us");
  await page.locator("button[data-desk-symbol]").first().click();
  await expect(page.locator(".ds-desk-mobile-tab-content .ds-ob-table tbody tr")).toHaveCount(21);
  expect(await page.evaluate(() => ({ kr: localStorage.getItem("ds-rsz:ds:kr:rail-orderbook"), us: localStorage.getItem("ds-rsz:ds:us:rail-orderbook") }))).toEqual({ kr: "200", us: "600" });
  saveArtifact(testInfo, "orderbook-mobile", { widths: [900, 901, 899, 412], rowHeights: heights, keys: { kr: 200, us: 600 }, resizableCount: 0 });
});
