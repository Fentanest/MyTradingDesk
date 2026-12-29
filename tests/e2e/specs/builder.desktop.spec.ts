import { readFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import { parseYamlToBuilderState } from "../../../apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/yamlImporter";
import type { StoredStrategy } from "../../../apps/open-trading-api/strategy_builder/frontend/src/types/builder";

test.use({ baseURL: process.env.WEB_GATEWAY_URL, launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH }, video: "off" });
const root = path.resolve(__dirname, "../../..");
const fixtureDir = path.join(root, "apps/open-trading-api/strategy_builder/frontend/src/lib/builder/fixtures");
const yamlFile = (mobile: boolean) => path.join(fixtureDir, `w6-${mobile ? "mobile" : "desktop"}.kis.yaml`);

test("전략 편집기: 서버 .kis.yaml 편집·저장·재열기·검증 오류·라이브 옵션 및 백테스트 링크 부재", async ({ page, isMobile }) => {
  const source = readFileSync(yamlFile(isMobile), "utf8");
  const state = parseYamlToBuilderState(source).state;
  const store = new Map<string, string>();
  let validateValid = true;
  await page.route("**/api/strategies", (route) =>
    route.fulfill({ json: { strategies: [...store.entries()].map(([id, yaml]) => ({ id, name: state.metadata.name, yaml })) } }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({
      json: validateValid
        ? { status: "success", report: { valid: true, errors: [], warnings: [] } }
        : { status: "success", report: { valid: false, errors: ["INVALID_WATCH_BOT_RULE"], warnings: [] } },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = new URL(route.request().url()).pathname.split("/").at(-2)!;
    if (method === "PUT") {
      const body = route.request().postDataJSON();
      store.set(id, body.yaml_content);
      return route.fulfill({
        json: { success: true, data: { id, storage_id: id, name: state.metadata.name, yaml: body.yaml_content, source_sha256: "a".repeat(64), readonly: false, template: false } },
      });
    }
    if (method === "DELETE") {
      store.delete(id);
      return route.fulfill({ json: { success: true, data: { id, deleted: true } } });
    }
    const yaml = store.get(id) ?? source;
    return route.fulfill({
      json: { success: true, data: { id, storage_id: id, name: state.metadata.name, yaml, source_sha256: "a".repeat(64), readonly: false, template: false } },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );
  await page.route("**/custom-strategies/import", (route) =>
    route.fulfill({ status: 409, json: { status: "error", message: "offline fixture" } }),
  );
  await page.route("**/api/strategies/execute", (route) =>
    route.fulfill({ json: { status: "success", results: [], logs: [] } }),
  );
  await page.route("**/dry-run/jobs", (route) =>
    route.fulfill({ status: 503, json: { message: "offline fixture" } }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.locator(".ds-topbar-title")).toHaveText("전략 편집기");
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  await expect(page.getByTestId("strategy-flow-editor")).toHaveAttribute("data-product-mode", "wts");
  await expect(page.getByTestId("toggle-live-options").locator("input")).toBeChecked();
  await expect(page.getByRole("link", { name: /백테스트/ })).toHaveCount(0);
  await expect(page.getByText("사용 재료", { exact: false })).toBeVisible();
  await expect(page.getByTestId("strategy-quick-switcher")).toBeVisible();

  // Save strategy to server .kis.yaml store and confirm it is listed & reloadable for watch-bot
  await page.getByRole("button", { name: "저장", exact: true }).click();
  await expect.poll(() => store.size).toBe(1);
  const [savedId] = [...store.keys()];
  await expect(page.getByTestId("strategy-quick-switcher").locator(`option[value="${savedId}"]`)).toHaveCount(1);

  // Invalid YAML validation error must be surfaced (never show 검증 통과)
  validateValid = false;
  await page.getByTestId("strategy-quick-switcher").selectOption(savedId);
  await expect(page.getByText("검증 통과")).toHaveCount(0);
  await expect(page.getByRole("alert").filter({ hasText: "INVALID_WATCH_BOT_RULE" })).toBeVisible();
});

test("레거시 보관함 전략(custom-strategies)은 워치봇 호환 섹션에서 편집기로 열 수 있고, 조회 실패(503)를 숨기지 않는다", async ({ page }) => {
  const source = readFileSync(yamlFile(false), "utf8");
  const state = parseYamlToBuilderState(source).state;
  const legacy: StoredStrategy = {
    id: "custom_legacy_1",
    name: state.metadata.name,
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state,
  };
  await page.route("**/api/strategies", (route) => route.fulfill({ json: { strategies: [] } }));
  await page.route("**/api/files/templates", (route) => route.fulfill({ json: { success: true, data: [], templates: [] } }));
  await page.route("**/api/strategies/validate", (route) => route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }));
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [legacy], count: 1 } } }),
  );
  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByRole("button", { name: /기존 보관함 전략/ })).toBeVisible();
  await page.getByRole("button", { name: /기존 보관함 전략/ }).click();
  await page.getByRole("button", { name: /편집기로 열기/ }).click();
  await expect(page.getByRole("status").filter({ hasText: "편집기에 열었습니다" })).toBeVisible();
});

test("레거시 보관함 전략(custom-strategies) GET 503 실패 시 오류 안내를 숨기지 않는다", async ({ page }) => {
  await page.route("**/api/strategies", (route) => route.fulfill({ json: { strategies: [] } }));
  await page.route("**/api/files/templates", (route) => route.fulfill({ json: { success: true, data: [], templates: [] } }));
  await page.route("**/api/strategies/validate", (route) => route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }));
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ status: 503, json: { error: "unavailable" } }),
  );
  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByRole("status").filter({ hasText: "기존 보관함 전략을 불러오지 못했습니다" })).toBeVisible();
});
