/** 요구 13(복원): 투자자 집계가 올바른 시장(코스닥을 코스피로 접지 않음)·주 단위·잠정 상태를 화면에 표시한다.
 * 원문: dc2216ec^ investor-aggregates-text.test.ts(소스 문자열) · 85191759^ ui_components_contracts.py KOSDAQ 시험을
 * 실제 렌더·요청 값 단언으로 바꾼 것. 모의 응답만 쓰는 같은-origin 격리 서버. */
import { test, expect } from "../support/n13-offline";

const base = process.env.WEB_GATEWAY_URL!;
test.use({ serviceWorkers: "block", video: "off", trace: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

const row = (rank: number, code: string, name: string) => ({ rank, code, name, current_price: 80000 + rank, change: 100, change_pct: 0.12, volume: 16561224,
  net_value: 69000, foreign_value: -57000, institution_value: 2000, investment_trust_value: 0, bank_value: 0, insurance_other_finance_value: 0,
  pension_value: 0, national_local_value: 0, other_value: 124000 });
const section0440 = (scope: string, label: string, metric: string) => ({ available: true, label: "외국인/기관 매매종목 가집계", scope, scope_label: label,
  metric, metric_label: metric === "qty" ? "수량" : "금액", unit_label: metric === "qty" ? "주" : "백만원", direction: "buy", direction_label: "순매수상위",
  rows: [row(1, "005930", "삼성전자")], row_count: 1, source: "kis" });
const table0441 = { label: "기관계", direction: "buy", available: true, rows: [], row_count: 0 };
const section0441 = (scope: string, label: string) => ({ available: true, label: "기관 순위", scope, scope_label: label, metric: "qty", unit_label: "주",
  sell_top: table0441, buy_top: table0441, note: "장중 입력 누계" });

test("investor aggregates: KOSDAQ is requested as KOSDAQ, volume says 주, data says provisional", async ({ page, isMobile }) => {
  test.setTimeout(120_000);
  const scopes: string[] = [];
  await page.route("**/auth/status", r => r.fulfill({ json: { configured: true, authenticated: true, time_anchor: { anchor_id: "a".repeat(32), server_ms: Date.now() } } }));
  await page.route("**/api/auth/status", r => r.fulfill({ json: { authenticated: true, mode: "prod", can_switch_mode: false, cooldown_remaining: 0 } }));
  await page.route("**/api/domestic-stock/quote/investor-aggregate-desk?*", r => {
    const u = new URL(r.request().url()); const scope = u.searchParams.get("scope") ?? ""; const metric = u.searchParams.get("metric") ?? "qty";
    scopes.push(scope);
    const label = ({ KOSPI: "코스피 전체", KOSDAQ: "코스닥 전체", KOSPI200: "코스피200" } as Record<string, string>)[scope] ?? scope;
    return r.fulfill({ json: { status: "success", data: { scope, scope_label: label, metric, metric_label: metric === "qty" ? "수량" : "금액", direction: "buy", direction_label: "순매수상위",
      fetched_at: "2026-11-12T01:00:00Z", hts_0440: section0440(scope, label, metric), hts_0441: section0441(scope, label) } } });
  });
  await page.route("**/api/markets/investor-daily-trend?*", r => r.fulfill({ json: { status: "success", data: { source: "kis", tr: "FHPTJ04040000", market: "kospi", exchange: "K", period: "D", count: 0, rows: [], unavailable_reason: "fixture" } } }));
  await page.goto(base + "/trading/markets/investor-aggregates");
  await expect(page.getByText("외국인/기관 매매종목 가집계").first()).toBeVisible();
  // 잠정 상태: 끝난 거래일도 가집계는 잠정치로 밝힌다.
  await expect(page.getByText("장중 잠정치").first()).toBeVisible();
  // 주 단위: 거래량 칸이 단위(주)를 밝힌다. 영원히 「확인 중」인 고정 문구는 없다.
  // 데스크톱 표는 머리글 옆에 「주」, 모바일 카드는 「거래량 (주)」 라벨로 단위를 밝힌다.
  if (isMobile) await expect(page.getByText("거래량 (주)").first()).toBeAttached(); // 카드 상세는 접혀 있다
  else await expect(page.locator("th", { hasText: "거래량" }).first()).toContainText("주");
  await expect(page.getByText("단위 확인 중")).toHaveCount(0);
  await expect(page.getByText("조회 범위 확인 중")).toHaveCount(0);
  await expect(page.getByText("기타법인·단체").first()).toBeAttached();
  await expect(page.getByText("16,561,224").first()).toBeAttached();
  // 코스닥을 눌러도 코스피로 접히지 않고 KOSDAQ 으로 요청한다.
  await page.getByRole("button", { name: "코스닥 전체", exact: true }).click();
  await expect.poll(() => scopes.includes("KOSDAQ")).toBe(true);
  await expect(page.getByText(/코스닥 전체 · 수량 기준/).first()).toBeAttached(); // 모바일은 부제가 접혀 보이지 않는다
  await expect(page.getByText(/범위 미제공/)).toHaveCount(0);
});
