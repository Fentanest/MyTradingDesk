/** N14-I/J portfolio display contract on the isolated N13 candidate.
 * Closed-session authority and official-close evidence are page-local fixtures;
 * no browser calendar or production endpoint participates in the assertion. */
import { mkdirSync, writeFileSync } from "node:fs";
import { createHash } from "node:crypto";
import path from "node:path";

import { expect, test } from "../support/n13-offline";
import { stage3Page, stage3Projection, stage3ReadRoutes } from "../support/n13-stage3-fixture";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const artifactDir = process.env.N13_ARTIFACT_DIR ?? "/tmp/n13-step1-artifacts";
const envelope = (data: unknown) => JSON.stringify({ status: "success", tr_id: "N14-IJ-FIXTURE", warnings: [], data });
const accountRef = "acct_abcdefghijklmnopqrstuvwx";
const batchRevision = (accountRevision: string) =>
  createHash("sha256").update(JSON.stringify({ [accountRef]: accountRevision })).digest("hex");
const pricingFields = (rate: string | null) => ({
  currency: "KRW", applicability_status: "charge", notional_rate: rate,
  calculation_unit: "order", rounding_mode: "down", rounding_increment: "1",
  calculation_order: ["rate", "round"], effective_from: "2026-09-05", effective_to: null,
  source_url: null, verified_at: null, evidence_kind: "user_provided",
  resolution_status: rate == null ? "unverified" : "user_asserted", resolver_eligible: rate != null,
});

test("N14 I J 폐장 추정 만료 스케줄과 전일 종가 방향", async ({ page, context }, testInfo) => {
  await page.addInitScript(() => {
    type MockSource = {
      url: string;
      readyState: number;
      onopen: ((event: Event) => void) | null;
      onmessage: ((event: MessageEvent) => void) | null;
      onerror: ((event: Event) => void) | null;
      close: () => void;
    };
    const sources: MockSource[] = [];
    class MockEventSource {
      static readonly CONNECTING = 0;
      static readonly OPEN = 1;
      static readonly CLOSED = 2;
      readonly url: string;
      readonly withCredentials = false;
      readyState = MockEventSource.CONNECTING;
      onopen: ((event: Event) => void) | null = null;
      onmessage: ((event: MessageEvent) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      constructor(url: string | URL) {
        this.url = String(url);
        sources.push(this);
        window.setTimeout(() => {
          if (this.readyState === MockEventSource.CLOSED) return;
          this.readyState = MockEventSource.OPEN;
          this.onopen?.(new Event("open"));
        }, 0);
      }
      addEventListener() {}
      removeEventListener() {}
      dispatchEvent() { return true; }
      close() { this.readyState = MockEventSource.CLOSED; }
    }
    Object.defineProperty(window, "EventSource", { value: MockEventSource, configurable: true });
    Object.assign(window, {
      __n14IJQuoteSourceCount: () => sources.filter((source) => source.url.includes("/realtime/stream?")).length,
    });
  });

  const data = stage3Page();
  await stage3ReadRoutes(page, data);

  const generation = "a".repeat(64);
  await page.route("**/api/markets/overseas/session-authority?**", async (route) => {
    const now = Math.floor(Date.now() / 1_000);
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        schema_version: 1,
        market: "us",
        exchange: "NAS",
        state: "closed",
        reason: "calendar_closed",
        as_of: now,
        valid_until: now + 25,
        active_session: null,
        trading_date: "2026-09-21",
        session_start_ts: null,
        calendar_state: "confirmed_closed",
        basis: "confirmed",
        slot_generation: generation,
        calendar_generation: generation,
        authority_generation: generation,
      }),
    });
  });

  let bootstrapRequests = 0;
  await page.route("**/api/markets/realtime/prices?**", async (route) => {
    const url = new URL(route.request().url());
    if (url.searchParams.get("include_stale") !== "true") return route.fallback();
    bootstrapRequests += 1;
    const codes = (url.searchParams.get("codes") ?? "AAPL").split(",").filter(Boolean);
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        source: "n14-ij-official-close",
        market: "us",
        quote_axis: "regular",
        quotes: codes.map((symbol) => ({
          kind: "snapshot",
          market: "us",
          symbol,
          quote_axis: "regular",
          price: 33.333,
          source: "daily_close",
          price_date: "2026-09-18",
          quoted_at: null,
          observed_at: "2026-09-21T01:00:00Z",
          stale_reason: "official_daily_close",
          durable_at: null,
        })),
      }),
    });
  });

  let projectionRequests = 0;
  let shortDeadlineRequest = 0;
  let settingsMutations = 0;
  const projectionRevisions: string[] = [];
  const projectionResponseRevisions: string[] = [];
  await page.route("**/api/portfolio/projection", async (route) => {
    projectionRequests += 1;
    const request = route.request().postDataJSON() as {
      valuation_basis?: string;
      pricing_revision_seen?: string;
      accounts?: Array<{ prices?: unknown[] }>;
      axis_states?: Array<{ market?: string; axis?: string; state?: string }>;
    };
    expect(request.valuation_basis).toBe("display");
    projectionRevisions.push(request.pricing_revision_seen ?? "");
    expect(request.accounts?.every((account) => account.prices?.length === 0)).toBe(true);
    expect(request.axis_states?.some((axis) => axis.market === "us" && axis.axis === "regular")).toBe(true);

    const closedAxis = request.axis_states?.some((axis) => axis.market === "us" && axis.axis === "regular" && axis.state === "closed") ?? false;
    const useShortDeadline = shortDeadlineRequest === 0 && bootstrapRequests === 1 && closedAxis;
    if (useShortDeadline) shortDeadlineRequest = projectionRequests;

    const response = stage3Projection(data, "UN");
    response.valuation_basis = "display";
    // Mutation responses carry an account revision. Batch projection responses
    // carry a hash over all account revisions, including for a one-account batch.
    response.pricing_revision = batchRevision(settingsMutations === 0 ? "account-initial" : `account-revision-${settingsMutations}`);
    projectionResponseRevisions.push(response.pricing_revision);
    response.recalc_identity = projectionRequests.toString(16).padStart(64, "0");
    response.next_revaluation_at = new Date(Date.now() + (useShortDeadline ? 700 : 30_000)).toISOString();
    response.next_revaluation_state = "scheduled";
    response.next_revaluation_reason = "calendar_transition";
    const dailyClose = 33.333;
    const previousClose = 34;
    const serverDirection = dailyClose > previousClose ? "up" : dailyClose < previousClose ? "down" : "flat";
    response.projections[0].projection_price = String(dailyClose);
    response.projections[0].quoted_at = null;
    response.projections[0].price_date = "2026-09-18";
    response.projections[0].source = "daily_close";
    response.projections[0].observed_at = "2026-09-21T01:00:00Z";
    response.projections[0].axis = "regular";
    response.projections[0].axis_state = "closed";
    response.projections[0].prev_close = String(previousClose);
    response.projections[0].day_change_direction = serverDirection;
    expect(response.projections[0].day_change_direction).toBe("down");
    await route.fulfill({ status: 200, contentType: "application/json", body: envelope(response) });
  });

  await page.goto(`${gateway}/trading/portfolio`, { waitUntil: "domcontentloaded" });
  const row = page.getByTestId("portfolio-holding-row");
  await expect(row).toHaveCount(1);
  const cells = row.getByRole("cell");
  await expect(cells.nth(4)).toContainText("33.33 USD");
  await expect(cells.nth(4)).toContainText("종가 · 9/18");
  await expect(cells.nth(4)).not.toContainText(/추정|공식 일봉|피드|캐시/);
  await expect(cells.nth(4)).toHaveClass(/ds-down/);
  await expect(cells.nth(6)).toHaveClass(/ds-up/);
  await expect(cells.nth(7)).toHaveClass(/ds-up/);
  await expect(page.getByRole("columnheader", { name: "현재가", exact: true })).toBeVisible();
  await expect.poll(() => bootstrapRequests).toBe(1);
  await expect.poll(() => page.evaluate(() => (
    window as unknown as { __n14IJQuoteSourceCount: () => number }
  ).__n14IJQuoteSourceCount())).toBe(1);
  await expect.poll(() => shortDeadlineRequest).toBeGreaterThan(0);
  await expect.poll(() => projectionRequests).toBe(shortDeadlineRequest + 1);

  const requestsAfterExpiry = projectionRequests;
  await page.waitForTimeout(1_200);
  expect(projectionRequests, "짧은 만료 뒤 재계산은 정확히 1회").toBe(requestsAfterExpiry);

  const settingsPage = await context.newPage();
  await settingsPage.route("**/api/system/ops/challenges", (route) => route.fulfill({
    status: 200, contentType: "application/json",
    body: JSON.stringify({ challenge_id: "challenge-1", expires_at: "2026-09-21T01:01:00Z", ttl_seconds: 60 }),
  }));
  const handlePricingSettings = async (route: import("@playwright/test").Route) => {
    const request = route.request();
    if (request.method() === "GET") {
      const current = settingsMutations === 0 ? null : pricingFields("0.0002");
      return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", data: {
        schema_version: 1,
        accounts: [{ broker: "kiwoom", broker_label: "키움증권", account_ref: accountRef }],
        selected_account_ref: accountRef,
        runtime_policy: { broker_projection_ttl_seconds: 30, quote_stale_seconds: 10, quote_future_skew_seconds: 5, projection_throttle_ms: 1000 },
        pricing_revision: settingsMutations === 0 ? "" : `account-revision-${settingsMutations}`, writes_locked: false, warnings: [],
        rows: [{ row_id: "kiwoom.kr.stock.krx", owner_array: "broker_pricing", component_id: "broker_commission", broker: "kiwoom", market: "KR", execution_venue: "KRX", instrument_type: "stock", account_type: "any", side: "any", default: pricingFields("0.00015"), current, editable: true, evidence_badge: "사용자제공", calculation_badge: current ? "계산 사용" : "미검증 · 계산 미사용" }],
      }, warnings: [] }) });
    }
    expect(request.headers()["x-wts-request"]).toBe("1");
    expect(request.headers().authorization).toBeUndefined();
    settingsMutations += 1;
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", data: {
      account_ref: accountRef, overrides: [], pricing_revision: `account-revision-${settingsMutations}`, request_id: `op-${settingsMutations}`, deduplicated: false,
    }, warnings: [] }) });
  };
  await settingsPage.route("**/api/portfolio/pricing/settings*", handlePricingSettings);
  await settingsPage.route("**/api/portfolio/pricing/settings/**", handlePricingSettings);
  await settingsPage.goto(`${gateway}/trading/settings`, { waitUntil: "domcontentloaded" });
  const feeRow = settingsPage.getByTestId("pricing-row-kiwoom.kr.stock.krx");
  await expect(feeRow).toBeVisible();
  // 대상 소멸: PricingSettingsPanel's token input was removed by AUTH-04.
  await expect(settingsPage.getByLabel("관리자 인증 토큰")).toHaveCount(0);
  // The rate input sits in a closed <details>; open it first (as pricing-settings.spec does). Input is percent.
  const feeInput = feeRow.getByLabel(/내 계좌 적용 요율 \(%\)$/);
  const openEditor = async () => { if (!(await feeInput.isVisible())) await feeRow.getByText("내 계좌 적용 요율").click(); };
  await openEditor();
  await feeInput.fill("0.02");
  await feeRow.getByRole("button", { name: "저장" }).click();
  await expect.poll(() => settingsMutations).toBe(1);
  await expect.poll(() => projectionRequests).toBe(requestsAfterExpiry + 1);
  const requestsAfterSettingsSave = projectionRequests;
  expect(projectionRevisions.at(-1)).toBe(batchRevision("account-initial"));
  expect(projectionResponseRevisions.at(-1)).toBe(batchRevision("account-revision-1"));
  await page.waitForTimeout(1_200);
  expect(projectionRequests, "설정 저장 revision 1회는 만료 전 재계산을 정확히 1회만 만든다").toBe(requestsAfterSettingsSave);

  await openEditor();
  await feeInput.fill("0.03");
  await feeRow.getByRole("button", { name: "저장" }).click();
  await expect.poll(() => settingsMutations).toBe(2);
  await expect.poll(() => projectionRequests).toBeLessThanOrEqual(requestsAfterSettingsSave + 1);
  await expect.poll(() => projectionResponseRevisions.at(-1)).toBe(batchRevision("account-revision-2"));
  expect(projectionRequests, "연속 저장 2회의 projection 요청은 저장 횟수를 넘지 않는다").toBe(requestsAfterSettingsSave + 1);
  expect(projectionRevisions.at(-1), "다음 요청은 직전 batch 집계 revision을 전달한다").toBe(batchRevision("account-revision-1"));
  const requestsAfterSecondSave = projectionRequests;
  await page.waitForTimeout(1_200);
  expect(projectionRequests, "마지막 batch 응답 채택은 추가 요청을 만들지 않는다").toBe(requestsAfterSecondSave);
  await settingsPage.close();

  const deviceDir = path.join(artifactDir, "screenshots", testInfo.project.name);
  mkdirSync(deviceDir, { recursive: true });
  const capture = path.join(deviceDir, "n14-ij-closed-estimate.png");
  await row.scrollIntoViewIfNeeded();
  await page.screenshot({ path: capture, fullPage: true });
  writeFileSync(path.join(deviceDir, "n14-ij-network-count.json"), `${JSON.stringify({
    bootstrap_requests: bootstrapRequests,
    sse_connections: await page.evaluate(() => (
      window as unknown as { __n14IJQuoteSourceCount: () => number }
    ).__n14IJQuoteSourceCount()),
    short_deadline_request: shortDeadlineRequest,
    projection_requests_after_expiry: requestsAfterExpiry,
    recalculations_after_short_expiry: requestsAfterExpiry - shortDeadlineRequest,
    projection_requests_after_settings_save: requestsAfterSettingsSave,
    recalculations_after_settings_save: requestsAfterSettingsSave - requestsAfterExpiry,
    projection_requests_after_second_settings_save: requestsAfterSecondSave,
    recalculations_after_two_settings_saves: requestsAfterSecondSave - requestsAfterExpiry,
    request_revisions: projectionRevisions,
    response_revisions: projectionResponseRevisions,
    post_expiry_observation_ms: 1_200,
  }, null, 2)}\n`);
});
