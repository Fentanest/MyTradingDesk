import { readFileSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import { parseYamlToBuilderState } from "../../../apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/yamlImporter";
import { buildYamlStrategy } from "../../../apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/yamlSerializer";
import type { StoredStrategy } from "../../../apps/open-trading-api/strategy_builder/frontend/src/types/builder";

test.use({ baseURL: process.env.WEB_GATEWAY_URL, launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH }, video: "off" });
const root = path.resolve(__dirname, "../../..");
const fixtureDir = path.join(root, "apps/open-trading-api/strategy_builder/frontend/src/lib/builder/fixtures");
const artifact = process.env.N13_ARTIFACT_DIR!;
const yamlFile = (mobile: boolean) => path.join(fixtureDir, `w6-${mobile ? "mobile" : "desktop"}.kis.yaml`);

test("W6: file and clipboard import, confirmed reload, watchbot selection and mock preview", async ({ page, isMobile }, info) => {
  const source = readFileSync(yamlFile(isMobile), "utf8");
  const state = parseYamlToBuilderState(source).state;
  let stored: StoredStrategy[] = [];
  const writes: unknown[] = [];
  const shots = path.join(artifact, "w6-photos"); mkdirSync(shots, { recursive: true });
  const validations: any[] = [];
  await page.route("**/api/strategies/validate", async route => {
    const body = route.request().postDataJSON();
    validations.push(body);
    expect(body.yaml).toBe(source);
    expect(body.builder_state).toEqual(JSON.parse(JSON.stringify(state)));
    await route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [], summary: { name: state.metadata.name } } } });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", async route => {
    if (route.request().method() === "POST") {
      const body = route.request().postDataJSON(); writes.push(body);
      expect(body.strategies).toBeUndefined(); stored.push(body.strategy);
    }
    return route.fulfill({ json: { status: "success", data: { strategies: stored, count: stored.length } } });
  });
  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.locator(".ds-topbar-title")).toHaveText("전략 가져오기");
  await expect(page.getByRole("button", { name: "새 전략", exact: true })).toHaveCount(0);
  await expect(page.getByRole("tab")).toHaveCount(0);
  await page.screenshot({ path: path.join(shots, `${info.project.name}-import-nav.png`) });
  await page.getByLabel("YAML 파일", { exact: true }).setInputFiles(yamlFile(isMobile));
  await page.getByRole("button", { name: "YAML 검사", exact: true }).click();
  await expect(page.getByRole("region", { name: "검사 결과" })).toContainText("검사 통과");
  await page.getByRole("region", { name: "검사 결과" }).screenshot({ path: path.join(shots, `${info.project.name}-validation.png`) });
  await page.getByRole("button", { name: "전략 가져오기", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("가져오기 완료");
  expect(JSON.parse(JSON.stringify(buildYamlStrategy(stored[0].state)))).toEqual(JSON.parse(JSON.stringify(buildYamlStrategy(state))));
  await page.reload({ waitUntil: "networkidle" });
  await expect(page.getByRole("region", { name: "가져온 전략 목록" })).toContainText(state.metadata.name);
  await page.getByRole("region", { name: "가져온 전략 목록" }).screenshot({ path: path.join(shots, `${info.project.name}-stored.png`) });
  // Clipboard paste uses the same importer. Explicit replacement keeps the ID.
  await page.getByLabel("YAML 붙여넣기").fill(source);
  await page.getByRole("button", { name: "YAML 검사" }).click();
  await page.getByLabel("보관 방식").selectOption(stored[0].id);
  await page.route("**/custom-strategies/import", async route => {
    const body = route.request().postDataJSON(); expect(body.expected).toEqual(stored[0]);
    writes.push(body); stored = [body.strategy];
    await route.fulfill({ json: { status: "success", data: { strategies: stored } } });
  });
  await page.getByRole("button", { name: "선택한 전략 교체 확인" }).click();
  await expect(page.getByRole("status")).toContainText("가져오기 완료");
  await page.route("**/dry-run/dashboard?*", route => route.fulfill({ json: { status: "success", data: {
    user_id: "w6", mode: "prod", workspace_kind: "dry-run", currency: "KRW", money_scale: 1,
    kill_switch: true, settings: {}, account: {}, performance: {}, jobs: [], stocks: [], account_sources: [], portfolio_positions: [], equity_tail: [],
  } } }));
  await page.route("**/api/execution/providers", route => route.fulfill({ json: { providers: [{ provider: "kis", profiles: ["prod"], fill_kind: "native" }], default_provider: "kis", default_profile: "prod" } }));
  await page.route("**/execution-capabilities?*", route => route.fulfill({ json: { status: "success", data: { slicing: false, cancel: false, venue_candidates: ["KRX"] } } }));
  await page.route("**/api/symbols/search?*", route => route.fulfill({ json: { status: "success", items: [{ code: "005930", name: "삼성전자", exchange: "kospi" }], total: 1 } }));
  await page.getByRole("link", { name: "워치봇에서 실행 설정" }).click();
  await page.getByRole("button", { name: "새 작업", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("combobox", { name: /^전략 기본 전략/ }).selectOption(`local_${stored[0].id}`);
  await expect(dialog.getByRole("combobox", { name: /^전략 기본 전략/ })).toHaveValue(`local_${stored[0].id}`);
  const preview: unknown[] = [];
  await page.route("**/api/strategies/execute", async route => { preview.push(route.request().postDataJSON()); await route.fulfill({ json: { status: "success", results: [], logs: [] } }); });
  await dialog.getByLabel("작업 이름").fill("W6 imported mock");
  await dialog.getByRole("button", { name: "2. 감시 종목", exact: true }).click();
  await dialog.getByPlaceholder("종목명·코드 검색").fill("005930");
  await dialog.getByRole("button", { name: /삼성전자.*005930/ }).first().click();
  await dialog.getByRole("button", { name: "1. 전략", exact: true }).click();
  await dialog.getByLabel("threshold", { exact: true }).fill("30");
  await dialog.getByRole("button", { name: "신호 미리보기", exact: true }).click();
  await expect.poll(() => preview.length).toBe(1);
  expect((preview[0] as any).builder_state).toEqual(stored[0].state);
  expect((preview[0] as any).params.threshold).toBe(30);
  await dialog.screenshot({ path: path.join(shots, `${info.project.name}-watchbot-selected.png`) });
  const saves: any[] = [];
  await page.route("**/dry-run/jobs", async route => {
    saves.push(route.request().postDataJSON());
    await route.fulfill({ status: 503, json: { message: "모의 저장 요청 확인" } });
  });
  await dialog.getByRole("button", { name: "2. 감시 종목", exact: true }).click();
  await dialog.getByLabel("대상 세션 (필수)").selectOption("J");
  await dialog.getByRole("button", { name: "6. 검토·확인", exact: true }).click();
  await dialog.getByRole("button", { name: "저장", exact: true }).click();
  await expect.poll(() => saves.length).toBe(1);
  expect(saves[0].builder_state).toEqual(stored[0].state);
  expect(saves[0].params.threshold).toBe(30);
  expect(saves[0].enabled).toBe(false);
  await expect(dialog.getByText("모의 저장 요청 확인", { exact: true })).toBeVisible();
  await dialog.screenshot({ path: path.join(shots, `${info.project.name}-watchbot-save-error.png`) });
  expect(validations.length).toBeGreaterThan(0);
  writeFileSync(path.join(artifact, `${info.project.name}-w6-import.json`), JSON.stringify({ writes, stored, preview, saves }, null, 2));
});

test("W6: unsupported YAML and failed GET never report import success or activate jobs", async ({ page }, info) => {
  let mutations = 0;
  // /api/strategies/validate is the read-only canonical check; it is not a write.
  page.on("request", request => { if (request.method() === "POST" && !request.url().endsWith("/api/strategies/validate")) mutations++; });
  await page.route("**/api/strategies/validate", route => route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }));
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", route => route.fulfill({ status: 503, json: { error: "unavailable" } }));
  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await page.getByLabel("YAML 붙여넣기").fill('version: "9.0"');
  await page.getByRole("button", { name: "YAML 검사" }).click();
  const alert = page.getByRole("alert").filter({ hasText: /.+/ });
  await expect(alert).toContainText("이 파일의 형식 버전(9.0)은 지원하지 않습니다. 백테스트 편집기에서 다시 내보내 주세요.");
  await expect(alert.locator("pre")).toHaveText('SCHEMA_VERSION_UNSUPPORTED: version="9.0"');
  await expect(alert.locator("pre")).toBeHidden();
  await expect(page.getByRole("button", { name: "전략 가져오기", exact: true })).toHaveCount(0);
  await alert.screenshot({ path: path.join(artifact, `${info.project.name}-unsupported.png`) });
  await page.screenshot({ path: path.join(artifact, `${info.project.name}-unsupported-page.png`), fullPage: true });
  await alert.getByText("기술 정보", { exact: true }).click();
  await expect(alert.locator("pre")).toBeVisible();
  await alert.screenshot({ path: path.join(artifact, `${info.project.name}-unsupported-details.png`) });
  // An unmapped contract code uses the common guidance and keeps its full path.
  await page.getByLabel("YAML 붙여넣기").fill(readFileSync(yamlFile(false), "utf8").replace("series_timeframe: 15m", "series_timeframe: 2w"));
  await expect(alert).toHaveCount(0);
  await page.getByRole("button", { name: "YAML 검사" }).click();
  await expect(alert).toContainText("가져올 수 없는 전략입니다. 백테스트 편집기에서 확인해 주세요.");
  await expect(alert.locator("pre")).toContainText('TIMEFRAME_UNSUPPORTED: strategy.entry.conditions[0].series_timeframe="2w"');
  await expect(alert.locator("pre")).toBeHidden();
  await page.getByLabel("YAML 붙여넣기").fill(readFileSync(yamlFile(false), "utf8"));
  await page.getByRole("button", { name: "YAML 검사" }).click();
  await page.getByRole("button", { name: "전략 가져오기", exact: true }).click();
  await expect(page.getByRole("alert").filter({ hasText: /.+/ })).toBeVisible();
  await expect(page.getByText(/가져오기 완료/)).toHaveCount(0);
  expect(mutations).toBe(0);
});
