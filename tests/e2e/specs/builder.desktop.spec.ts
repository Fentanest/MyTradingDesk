import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import { parseYamlToBuilderState } from "../../../apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/yamlImporter";
import type { StoredStrategy } from "../../../apps/open-trading-api/strategy_builder/frontend/src/types/builder";

test.use({ baseURL: process.env.WEB_GATEWAY_URL, launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH }, video: "off" });
const root = path.resolve(__dirname, "../../..");
const fixtureDir = path.join(root, "apps/open-trading-api/strategy_builder/frontend/src/lib/builder/fixtures");
const yamlFile = (mobile: boolean) => path.join(fixtureDir, `w6-${mobile ? "mobile" : "desktop"}.kis.yaml`);

function strategyInfoFromYaml(id: string, yamlText: string) {
  const parsed = parseYamlToBuilderState(yamlText).state;
  return {
    id,
    name: parsed.metadata.name || id,
    description: parsed.metadata.description || "",
    category: parsed.metadata.category || "custom",
    params: parsed.algorithm.runtimeParams.map((p) => ({
      name: p.name,
      label: p.label,
      type: p.type ?? "number",
      default: p.defaultValue,
      min: p.min,
      max: p.max,
      step: p.step,
      description: p.description,
    })),
    yaml: yamlText,
  };
}

test("전략 편집기: 서버 .kis.yaml 편집·저장·검증 오류·라이브 옵션·백테스트 링크 부재 및 워치봇 전체 왕복", async ({ page, isMobile }) => {
  const source = readFileSync(yamlFile(isMobile), "utf8");
  const store = new Map<string, string>();
  let validateValid = true;
  const previewRequests: Array<{ strategy_id?: string; params?: Record<string, unknown> }> = [];
  const saveJobRequests: Array<{ strategy_id?: string; params?: Record<string, unknown>; enabled?: boolean }> = [];

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/files/templates/*", (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-1) ?? "");
    const yamlText = store.get(id) ?? source;
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      json: { success: true, data: { id, name: info.name, yaml: yamlText } },
    });
  });
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({
      json: validateValid
        ? { status: "success", report: { valid: true, errors: [], warnings: [] } }
        : { status: "success", report: { valid: false, errors: ["INVALID_WATCH_BOT_RULE"], warnings: [] } },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON();
      store.set(id, body.yaml_content);
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        json: {
          success: true,
          data: {
            id,
            storage_id: id,
            name: info.name,
            yaml: body.yaml_content,
            source_sha256: "a".repeat(64),
            readonly: false,
            template: false,
          },
        },
      });
    }
    if (method === "DELETE") {
      store.delete(id);
      return route.fulfill({ json: { success: true, data: { id, deleted: true } } });
    }
    const yamlText = store.get(id) ?? source;
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: yamlText,
          source_sha256: "a".repeat(64),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );
  await page.route("**/custom-strategies/import", (route) =>
    route.fulfill({ status: 409, json: { status: "error", message: "offline fixture" } }),
  );
  await page.route("**/api/auto-trading/dry-run/dashboard*", (route) =>
    route.fulfill({
      json: {
        status: "success",
        data: {
          user_id: "w6",
          mode: "prod",
          workspace_kind: "dry-run",
          currency: "KRW",
          money_scale: 1,
          kill_switch: true,
          settings: {},
          account: {},
          performance: {},
          jobs: [],
          stocks: [],
          account_sources: [],
          portfolio_positions: [],
          equity_tail: [],
        },
      },
    }),
  );
  await page.route("**/api/execution/providers", (route) =>
    route.fulfill({
      json: {
        providers: [{ provider: "kis", profiles: ["prod"], fill_kind: "native" }],
        default_provider: "kis",
        default_profile: "prod",
      },
    }),
  );
  await page.route("**/execution-capabilities*", (route) =>
    route.fulfill({
      json: { status: "success", data: { slicing: false, cancel: false, venue_candidates: ["KRX"] } },
    }),
  );
  await page.route("**/api/markets/realtime/keys*", (route) =>
    route.fulfill({ json: { status: "success", keys: [] } }),
  );
  await page.route("**/api/symbols/search*", (route) =>
    route.fulfill({
      json: {
        status: "success",
        items: [{ code: "005930", name: "삼성전자", exchange: "kospi" }],
        total: 1,
      },
    }),
  );
  await page.route("**/api/strategies/execute", (route) => {
    previewRequests.push(route.request().postDataJSON());
    return route.fulfill({ json: { status: "success", results: [], logs: [] } });
  });
  await page.route("**/dry-run/jobs", (route) => {
    saveJobRequests.push(route.request().postDataJSON());
    return route.fulfill({ status: 503, json: { message: "모의 저장 요청 확인" } });
  });

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.locator(".ds-topbar-title")).toHaveText("전략 편집기");
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  await expect(page.getByTestId("strategy-flow-editor")).toHaveAttribute("data-product-mode", "wts");
  await expect(page.getByTestId("toggle-live-options").locator("input")).toBeChecked();
  await expect(page.getByRole("link", { name: /백테스트/ })).toHaveCount(0);
  await expect(page.locator('[aria-label="사용 재료"]')).toBeVisible();
  await expect(page.getByTestId("strategy-quick-switcher")).toBeVisible();

  // Import w6-desktop.kis.yaml (contains `threshold` param) via YAML dialog and save to server store
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await page.getByLabel("전략 YAML").fill(source);
  await page.getByRole("button", { name: "흐름도에 반영", exact: true }).click();
  await page.getByRole("button", { name: "저장", exact: true }).click();
  await expect.poll(() => store.size).toBe(1);
  const [savedId] = [...store.keys()];
  await expect(page.getByTestId("strategy-quick-switcher").locator(`option[value="${savedId}"]`)).toHaveCount(1);

  // Invalid YAML validation error must surface Korean guidance while preserving raw server rejection code
  validateValid = false;
  await page.getByLabel("전략 이름").fill("검증 오류 확인");
  const statusBadge = page.getByTestId("strategy-intent-summary").getByRole("status");
  await expect(statusBadge).toContainText("서버 검증에서 거절되었습니다: INVALID_WATCH_BOT_RULE");
  await expect(statusBadge.filter({ hasText: "검증 통과" })).toHaveCount(0);

  // Restore clean saved state before navigating to WatchBot (avoid unsaved-changes guard)
  validateValid = true;
  await page.getByLabel("전략 이름").fill("워치봇 왕복 전략");
  await expect(statusBadge).toContainText("검증 통과");
  await page.getByRole("button", { name: "저장", exact: true }).click();
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // Full WatchBot round-trip: select saved strategy -> configure stock/session/threshold=30 -> preview -> save
  await page.getByRole("link", { name: "워치봇 실행", exact: true }).click();
  await expect(page).toHaveURL(/\/trading\/watch-bot/);
  await page.getByRole("button", { name: "새 작업", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.locator("#watchbot-strategy-select")).toBeVisible();
  await dialog.locator("#watchbot-strategy-select").selectOption(savedId);
  await expect(dialog.locator("#watchbot-strategy-select")).toHaveValue(savedId);
  await dialog.getByLabel("작업 이름").fill("W6 R3 WatchBot Roundtrip");
  await dialog.getByRole("button", { name: "2. 감시 종목", exact: true }).click();
  await dialog.getByPlaceholder("종목명·코드 검색").fill("005930");
  await dialog.getByRole("button", { name: /삼성전자.*005930/ }).first().click();
  await dialog.getByLabel("대상 세션 (필수)").selectOption("J");
  await dialog.getByRole("button", { name: "1. 전략", exact: true }).click();
  await dialog.getByLabel("threshold", { exact: true }).fill("30");
  await dialog.getByRole("button", { name: "신호 미리보기", exact: true }).click();
  await expect.poll(() => previewRequests.length).toBe(1);
  expect(previewRequests[0].strategy_id).toBe(savedId);
  expect(previewRequests[0].params?.threshold).toBe(30);

  await dialog.getByRole("button", { name: "6. 검토·확인", exact: true }).click();
  await dialog.getByRole("button", { name: "저장", exact: true }).click();
  await expect.poll(() => saveJobRequests.length).toBe(1);
  expect(saveJobRequests[0].strategy_id).toBe(savedId);
  expect(saveJobRequests[0].params?.threshold).toBe(30);
  expect(saveJobRequests[0].enabled).toBe(false);
  await expect(dialog.getByText("모의 저장 요청 확인", { exact: true })).toBeVisible();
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

test("R4: 빈 청산 조건 + 시간 청산(maxDays=3) + ELSE IF + =/between/rising 조건 저장·재열기 시 외부 그래프 잠금 없음", async ({ page }) => {
  const store = new Map<string, string>();
  const putStatuses: number[] = [];

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({
      json: { status: "success", report: { valid: true, errors: [], warnings: [] } },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON();
      store.set(id, body.yaml_content);
      putStatuses.push(200);
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: {
            id,
            storage_id: id,
            name: info.name,
            yaml: body.yaml_content,
            source_sha256: "b".repeat(64),
            readonly: false,
            template: false,
          },
        },
      });
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: yamlText,
          source_sha256: "b".repeat(64),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();

  // Open volatility_trailing starter (empty exit.conditions, protection-only)
  await page.getByRole("button", { name: /새 전략 \/ 템플릿/ }).click();
  await page.getByRole("button", { name: /20일 최고가 돌파 매수/ }).click();
  await expect(page.getByLabel("전략 이름")).toHaveValue("20일 최고가 돌파");

  // Add ELSE IF branch on entry -> upgrades to algorithm_graph
  await page.locator('section[aria-label="신규 진입 판정"]').getByRole("button", { name: /\+ 아니면 \(ELSE IF\) 분기 추가/ }).click();
  await page.locator('section[aria-label="신규 진입 판정"]').getByPlaceholder("예: rsi14 < 35").fill("close > open");
  await page.locator('section[aria-label="신규 진입 판정"]').getByRole("button", { name: "분기 추가", exact: true }).click();
  await expect(page.getByText("자동 확장 모드", { exact: true })).toBeVisible();

  // Set time_stop maxDays=3
  await page.locator('section[aria-label="상시 보호 규칙"]').getByRole("button", { name: /시간 청산/ }).click();
  await page.getByLabel("최대 보유 거래일 수").fill("3");
  await expect(page.locator('section[aria-label="상시 보호 규칙"]').getByRole("button", { name: /시간 청산 \(3일\)/ })).toBeVisible();

  // Test = (equals), between, and rising operators in entry condition -> save -> reload -> no foreign-graph-warning
  const entrySection = page.locator('section[aria-label="신규 진입 판정"]');
  for (const opLabel of ["=", "사이", "연속 상승 ↑"] as const) {
    await entrySection.getByRole("button", { name: "수정", exact: true }).first().click();
    await entrySection.getByRole("button", { name: opLabel, exact: true }).click();
    await entrySection.getByRole("button", { name: "완료", exact: true }).click();

    const prevPuts = putStatuses.length;
    await page.getByRole("button", { name: "저장", exact: true }).click();
    await expect.poll(() => putStatuses.length).toBe(prevPuts + 1);
    expect(putStatuses.at(-1)).toBe(200);

    const [savedId] = [...store.keys()];
    await expect(page.getByTestId("foreign-graph-warning")).toHaveCount(0);

    // Reload saved strategy via quick switcher and verify reopen succeeds without foreign-graph-warning
    await page.getByTestId("strategy-quick-switcher").selectOption(savedId);
    await expect(page.getByRole("status").filter({ hasText: "전략을 불러왔습니다" })).toBeVisible();
    await expect(page.getByTestId("foreign-graph-warning")).toHaveCount(0);
    await expect(page.getByRole("alert").filter({ hasText: "RISK_NODE_CONFIG_MISSING" })).toHaveCount(0);
  }
});

test("R5: R4-MAJOR-2 HH:MM 자동 정규화·빈칸 생략 저장 및 R4-MINOR-3 확인 모달 중앙 정렬·Pretendard 글꼴", async ({ page }) => {
  const store = new Map<string, string>();
  const putLog: Array<{ id: string; yaml: string; status: number }> = [];

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({
      json: { status: "success", report: { valid: true, errors: [], warnings: [] } },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string };
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: {
            id,
            storage_id: id,
            name: info.name,
            yaml: body.yaml_content,
            source_sha256: "c".repeat(64),
            readonly: false,
            template: false,
          },
        },
      });
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: yamlText,
          source_sha256: "c".repeat(64),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();

  const protSection = page.locator('section[aria-label="상시 보호 규칙"]');
  await protSection.getByRole("button", { name: /시간 청산/ }).click();
  await protSection.getByLabel("시간 청산 사용").check();
  await protSection.getByLabel("최대 보유 봉 수").fill("5");
  const forceExitInput = protSection.getByLabel("강제 청산 시각 (HH:MM)");
  await forceExitInput.fill("1515");
  await forceExitInput.blur();
  await expect(forceExitInput).toHaveValue("15:15");

  await protSection.getByRole("button", { name: /진입 허용 시간/ }).click();
  await protSection.getByLabel("진입 시간 제한").check();
  const startInput = protSection.getByLabel("시작 (HH:MM)");
  const endInput = protSection.getByLabel("종료 (HH:MM)");
  await startInput.fill("0905");
  await startInput.blur();
  await expect(startInput).toHaveValue("09:05");
  await endInput.fill("1500");
  await endInput.blur();
  await expect(endInput).toHaveValue("15:00");

  await page.getByRole("button", { name: "저장", exact: true }).click();
  await expect.poll(() => putLog.length).toBe(1);
  expect(putLog[0].status).toBe(200);
  expect(putLog[0].yaml).toMatch(/force_exit_at_hhmm:\s*['"]?15:15['"]?/);
  expect(putLog[0].yaml).toMatch(/allow_entry_after_hhmm:\s*['"]?09:05['"]?/);
  expect(putLog[0].yaml).toMatch(/allow_entry_before_hhmm:\s*['"]?15:00['"]?/);

  // Clear force_exit_at_hhmm to "" with maxBars=5 -> save -> 200 OK & key omitted
  await protSection.getByRole("button", { name: /시간 청산/ }).click();
  await protSection.getByLabel("강제 청산 시각 (HH:MM)").fill("");
  await protSection.getByLabel("강제 청산 시각 (HH:MM)").blur();
  await page.getByRole("button", { name: "저장", exact: true }).click();
  await expect.poll(() => putLog.length).toBe(2);
  expect(putLog[1].status).toBe(200);
  expect(putLog[1].yaml).not.toContain("force_exit_at_hhmm");
  expect(putLog[1].yaml).toContain("max_bars: 5");

  // R4-MINOR-3: Check unsaved-changes-dialog centering and Pretendard font on WTS
  await page.getByLabel("전략 이름").fill("미저장 테스트");
  await page.getByRole("button", { name: /새 전략 \/ 템플릿/ }).click();
  await page.getByRole("button", { name: /단기선이 장기선을 넘으면 매수/ }).click();
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");
  await expect(dirtyDlg).toBeVisible();
  const box = await dirtyDlg.boundingBox();
  expect(box).not.toBeNull();
  const vp = page.viewportSize()!;
  expect(box!.x).toBeGreaterThanOrEqual(8);
  expect(Math.abs(box!.x + box!.width / 2 - vp.width / 2)).toBeLessThanOrEqual(8);
  expect(box!.y).toBeGreaterThan(50);
  const fontFamily = await dirtyDlg.evaluate((el) => getComputedStyle(el).fontFamily);
  expect(fontFamily).toContain("Pretendard");
  await dirtyDlg.getByRole("button", { name: "계속 편집", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
});

test("R6-BLOCKING-1 (WTS): 조건 값 한 글자씩 입력 시 화면 오류 없음·한국어 안내·저장 차단 및 복구", async ({ page }) => {
  const store = new Map<string, string>();
  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions", (route) =>
    route.fulfill({ json: { success: true, data: { versions: [] } } }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string };
      store.set(id, body.yaml_content);
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: { id, storage_id: id, name: info.name, yaml: body.yaml_content, source_sha256: "d".repeat(64), readonly: false, template: false },
        },
      });
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: { id, storage_id: id, name: info.name, yaml: yamlText, source_sha256: "d".repeat(64), readonly: false, template: false },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  const clearAndType = async (locator: import("@playwright/test").Locator, text: string) => {
    await locator.click();
    await locator.press("ControlOrMeta+a");
    await locator.press("Backspace");
    for (const ch of text) {
      await page.keyboard.type(ch);
    }
  };

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();

  const entrySection = page.locator('section[aria-label="신규 진입 판정"]');
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const buildErrBanner = page.getByTestId("strategy-build-error");

  await entrySection.getByRole("button", { name: "수정", exact: true }).first().click();

  // 1) between: lower 30, upper cleared -> type '7' -> type '0' (30~70)
  await entrySection.getByRole("button", { name: "사이", exact: true }).click();
  const lowInput = entrySection.getByPlaceholder("숫자 / $값").nth(0);
  const highInput = entrySection.getByPlaceholder("숫자 / $값").nth(1);
  await clearAndType(lowInput, "30");
  await highInput.click();
  await highInput.press("ControlOrMeta+a");
  await highInput.press("Backspace");
  await expect(buildErrBanner).toContainText("하한과 상한");
  await expect(saveBtn).toBeDisabled();
  await page.keyboard.type("7");
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  await expect(page.getByText("화면 오류")).toHaveCount(0);
  await expect(buildErrBanner).toContainText("하한은 상한 이하");
  await expect(saveBtn).toBeDisabled();
  await page.keyboard.type("0");
  await expect(buildErrBanner).toHaveCount(0);
  await expect(highInput).toHaveValue("70");
  await expect(saveBtn).toBeEnabled();

  // 2) between: lower typed '1', '5', '0' while upper is 100 -> error & disabled -> corrected to '50'
  await clearAndType(highInput, "100");
  await clearAndType(lowInput, "150");
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  await expect(buildErrBanner).toContainText("하한은 상한 이하");
  await expect(saveBtn).toBeDisabled();
  await clearAndType(lowInput, "50");
  await expect(buildErrBanner).toHaveCount(0);
  await expect(saveBtn).toBeEnabled();

  // 3) rising: lookback cleared -> type '1' -> type '0' (10)
  await entrySection.getByRole("button", { name: "연속 상승 ↑", exact: true }).click();
  const lookbackInput = entrySection.getByLabel(/연속 봉 수/);
  await lookbackInput.click();
  await lookbackInput.press("ControlOrMeta+a");
  await lookbackInput.press("Backspace");
  await expect(buildErrBanner).toContainText("연속 상승·하락 봉 수");
  await expect(saveBtn).toBeDisabled();
  await page.keyboard.type("1");
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  await expect(buildErrBanner).toContainText("연속 상승·하락 봉 수");
  await expect(saveBtn).toBeDisabled();
  await page.keyboard.type("0");
  await expect(buildErrBanner).toHaveCount(0);
  await expect(lookbackInput).toHaveValue("10");
  await expect(saveBtn).toBeEnabled();

  // 4) slopeBars: '>' -> advanced -> type '1' -> type '0' (10)
  await entrySection.getByRole("button", { name: ">", exact: true }).click();
  await entrySection.getByRole("button", { name: /고급 봉 · 지수 · 기울기/ }).click();
  const slopeInput = entrySection.getByLabel(/좌변 기울기/);
  await slopeInput.click();
  await page.keyboard.type("1");
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  await expect(buildErrBanner).toContainText("좌변 기울기 봉 수");
  await expect(saveBtn).toBeDisabled();
  await page.keyboard.type("0");
  await expect(buildErrBanner).toHaveCount(0);
  await expect(slopeInput).toHaveValue("10");
  await expect(saveBtn).toBeEnabled();

  // 5) ÷ 나누기 scalar cleared -> type '0', '.', '5' (0.5)
  await entrySection.getByLabel("우변 배수/보정").selectOption("div");
  const scalarInput = entrySection.getByLabel("보정값", { exact: true });
  await scalarInput.click();
  await scalarInput.press("ControlOrMeta+a");
  await scalarInput.press("Backspace");
  await expect(buildErrBanner).toContainText("우변 보정값");
  await expect(saveBtn).toBeDisabled();
  await page.keyboard.type("0");
  await expect(buildErrBanner).toContainText("0을 사용할 수 없습니다");
  await expect(saveBtn).toBeDisabled();
  await page.keyboard.type(".");
  await expect(scalarInput).toHaveValue("0.");
  await expect(buildErrBanner).toContainText("0을 사용할 수 없습니다");
  await page.keyboard.type("5");
  await expect(buildErrBanner).toHaveCount(0);
  await expect(scalarInput).toHaveValue("0.5");
  await expect(saveBtn).toBeEnabled();

  // 6) within_bars: type '0' -> Korean error, [저장] disabled -> type '5' -> re-enable & save succeeds
  await entrySection.getByLabel("시간 조건").selectOption("within_bars");
  const temporalInput = entrySection.getByLabel("봉 수 (N)");
  await clearAndType(temporalInput, "0");
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  await expect(buildErrBanner).toContainText("시간 조건(연속·이내) 봉 수");
  await expect(saveBtn).toBeDisabled();
  await clearAndType(temporalInput, "5");
  await expect(buildErrBanner).toHaveCount(0);
  await expect(temporalInput).toHaveValue("5");
  await expect(saveBtn).toBeEnabled();

  await saveBtn.click();
  await expect.poll(() => store.size).toBe(1);
  const [savedYaml] = [...store.values()];
  expect(savedYaml).toContain("slope_bars: 10");
  expect(savedYaml).toContain("compare_scalar: 0.5");
  expect(savedYaml).toContain("bars: 5");
});

test("R7 (WTS): R6-BLOCKING-1 지표 소수/$param/분할매매·R6-MAJOR-1 YAML 반영 미저장 보호·R6-MINOR-3 YAML 오류 안내", async ({ page }) => {
  const stratA = `version: "1.2"
metadata:
  name: WTS 전략 A
  description: R7 WTS A
  tags: []
strategy:
  id: wts_strat_a
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: 100
  exit:
    logic: OR
    conditions: []
watch_bot:
  signal_timeframe: 1d
`;
  const stratB = stratA.replace("WTS 전략 A", "WTS 전략 B").replace("wts_strat_a", "wts_strat_b").replace("value: 100", "value: 200");
  const store = new Map<string, string>([
    ["wts_strat_a", stratA],
    ["wts_strat_b", stratB],
  ]);
  const putLog: Array<{ id: string; yaml: string }> = [];

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions", (route) =>
    route.fulfill({ json: { success: true, data: { versions: [] } } }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string };
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: { id, storage_id: id, name: info.name, yaml: body.yaml_content, source_sha256: "e".repeat(64), readonly: false, template: false },
        },
      });
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: { id, storage_id: id, name: info.name, yaml: yamlText, source_sha256: "e".repeat(64), readonly: false, template: false },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  const clearAndType = async (locator: import("@playwright/test").Locator, text: string) => {
    await locator.click();
    await locator.press("ControlOrMeta+a");
    await locator.press("Backspace");
    for (const ch of text) {
      await page.keyboard.type(ch);
    }
  };

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const ingredients = page.locator('section[aria-label="사용 재료"]');

  // Open saved WTS strategy A
  await page.getByTestId("strategy-quick-switcher").selectOption("wts_strat_a");
  await expect(page.getByLabel("전략 이름")).toHaveValue("WTS 전략 A");

  // 1) R6-BLOCKING-1: Bollinger std char-by-char (2.5, 0.02, 25 warning, $bb_std) + trading stageAction value (12.5)
  await ingredients.getByRole("button", { name: /지표 추가/ }).click();
  await ingredients.getByLabel("지표 검색").fill("볼린저");
  await ingredients.getByRole("button", { name: "추가", exact: true }).click();
  await ingredients.getByRole("button", { name: /볼린저/ }).first().click();

  const stdInput = ingredients.getByLabel("std", { exact: true });
  await clearAndType(stdInput, "2.5");
  await expect(stdInput).toHaveValue("2.5");
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(1);
  expect(putLog[0].yaml).toMatch(/std:\s*2\.5\b/);
  expect(putLog[0].yaml).not.toMatch(/std:\s*25\b/);

  await clearAndType(stdInput, "0.02");
  await expect(stdInput).toHaveValue("0.02");
  await expect(ingredients.getByTestId("indicator-param-range-warning")).toBeVisible();
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(2);
  expect(putLog[1].yaml).toMatch(/std:\s*0\.02\b/);

  await clearAndType(stdInput, "25");
  await expect(ingredients.getByTestId("indicator-param-range-warning")).toContainText("권장 범위");

  await ingredients.getByRole("button", { name: /\$매개변수/ }).click();
  await ingredients.getByLabel("코드명 ($)").fill("bb_std");
  await ingredients.getByLabel("표시 이름").fill("볼린저 배수");
  await ingredients.getByLabel("형식").selectOption("float");
  await ingredients.getByLabel("기본값").fill("2.5");
  await ingredients.getByRole("button", { name: "저장", exact: true }).click();
  await ingredients.getByRole("button", { name: /볼린저/ }).first().click();
  await clearAndType(ingredients.getByLabel("std", { exact: true }), "$bb_std");
  await expect(ingredients.getByLabel("std", { exact: true })).toHaveValue("$bb_std");
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(3);
  expect(putLog[2].yaml).toMatch(/std:\s*['"]?\$bb_std['"]?/);
  await ingredients.getByRole("button", { name: "완료", exact: true }).click();

  // Trading stageAction scale_out value 12.5 typed char-by-char
  const exitSection = page.locator('section[aria-label="보유 중 청산 · 분할매매 판정"]');
  await exitSection.getByRole("button", { name: /\+ 추가매수 · 분할매도/ }).click();
  await exitSection.getByRole("button", { name: "조건 추가", exact: true }).last().click();
  await exitSection.getByLabel("분할매매 행동").selectOption("scale_out");
  const stageValInput = exitSection.getByLabel("값", { exact: true });
  await clearAndType(stageValInput, "12.5");
  await expect(stageValInput).toHaveValue("12.5");
  await exitSection.getByRole("button", { name: "완료", exact: true }).click();
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(4);
  expect(putLog[3].yaml).toMatch(/sizing_value:\s*12\.5\b/);
  expect(putLog[3].yaml).not.toMatch(/sizing_value:\s*125\b/);

  // 2) R6-MAJOR-1: Edit YAML 100 -> 777 -> 흐름도에 반영 -> dirty === true -> switch to B opens unsaved dialog
  store.set("wts_strat_a", stratA);
  await page.getByTestId("strategy-quick-switcher").selectOption("wts_strat_a");
  await expect(page.getByLabel("전략 이름")).toHaveValue("WTS 전략 A");
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  const yamlTextarea = page.getByLabel("전략 YAML");
  const origYaml = await yamlTextarea.inputValue();
  await yamlTextarea.fill(origYaml.replace("value: 100", "value: 777"));
  await page.getByRole("button", { name: "흐름도에 반영", exact: true }).click();
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();
  await page.getByTestId("strategy-quick-switcher").selectOption("wts_strat_b");
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "계속 편집", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();

  // 3) R6-MINOR-3: Invalid YAML inside YAML dialog shows Korean yaml-dialog-error alert
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await yamlTextarea.fill('version: "1.2"\nstrategy:\n  id: [broken');
  await page.getByRole("button", { name: "흐름도에 반영", exact: true }).click();
  await expect(page.getByTestId("yaml-dialog-error")).toContainText("YAML 문법 오류");

  await yamlTextarea.fill('version: "1.2"\nmetadata:\n  name: Missing\n');
  await page.getByRole("button", { name: "흐름도에 반영", exact: true }).click();
  await expect(page.getByTestId("yaml-dialog-error")).toContainText("strategy 섹션");

  await yamlTextarea.fill(`version: "1.2"
metadata:
  name: 잘못된 범위
strategy:
  id: bad_between
  builder_mode: stage_builder
  entry:
    logic: AND
    conditions:
      - indicator: close
        operator: between
        compare_low: 150
        compare_high: 100
  exit:
    logic: OR
    conditions: []
`);
  await page.getByRole("button", { name: "흐름도에 반영", exact: true }).click();
  await expect(page.getByTestId("yaml-dialog-error")).toContainText("하한은 상한 이하");
  await expect(page.getByTestId("yaml-dialog-error")).not.toContainText("BETWEEN_BOUNDS_INVALID");
});

test("R8 (WTS): R7-MAJOR-1 숫자 초안·의미 차단 및 R7-MINOR-1 느린 저장/복제/복원/이력 경합 보호", async ({ page }) => {
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const stratA = `version: "1.2"
metadata:
  name: WTS 전략 A
  description: R8 WTS A
  tags: []
strategy:
  id: wts_strat_a
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: 100
  exit:
    logic: OR
    conditions: []
watch_bot:
  signal_timeframe: 1d
`;
  const stratB = stratA
    .replace("WTS 전략 A", "WTS 전략 B")
    .replace("R8 WTS A", "R8 WTS B")
    .replace("wts_strat_a", "wts_strat_b")
    .replace("value: 100", "value: 200");
  const stratARestored = stratA.replace("value: 100", "value: 888");

  const store = new Map<string, string>([
    ["wts_strat_a", stratA],
    ["wts_strat_b", stratB],
  ]);
  const putLog: Array<{ id: string; yaml: string; status: number }> = [];
  const putDelayById = new Map<string, number>();
  let duplicateDelayMs = 0;
  let restoreDelayMs = 0;
  const versionsDelayById = new Map<string, number>();

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions/*/restore", async (route) => {
    const parts = new URL(route.request().url()).pathname.split("/");
    const id = decodeURIComponent(parts[3] ?? "");
    if (restoreDelayMs > 0) await new Promise((r) => setTimeout(r, restoreDelayMs));
    store.set(id, stratARestored);
    const info = strategyInfoFromYaml(id, stratARestored);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: stratARestored,
          source_sha256: sha(stratARestored),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/strategies/*/versions", async (route) => {
    const parts = new URL(route.request().url()).pathname.split("/");
    const id = decodeURIComponent(parts[3] ?? "");
    const ms = versionsDelayById.get(id) ?? 0;
    if (ms > 0) await new Promise((r) => setTimeout(r, ms));
    const versions =
      id === "wts_strat_a"
        ? [{ version_id: "v_a_1", saved_at: "2026-12-29 10:00 (WTS-A버전)", sha256: "a".repeat(64) }]
        : [{ version_id: "v_b_1", saved_at: "2026-12-29 11:00 (WTS-B버전)", sha256: "b".repeat(64) }];
    return route.fulfill({ json: { success: true, data: { versions } } });
  });
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string; expected_sha256?: string | null };
      const delayMs = id.includes("_copy") ? duplicateDelayMs : (putDelayById.get(id) ?? 0);
      if (delayMs > 0) await new Promise((r) => setTimeout(r, delayMs));
      const existing = store.get(id);
      if (existing && body.expected_sha256 && body.expected_sha256 !== sha(existing)) {
        putLog.push({ id, yaml: body.yaml_content, status: 409 });
        return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
      }
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: {
            id,
            storage_id: id,
            name: info.name,
            yaml: body.yaml_content,
            source_sha256: sha(body.yaml_content),
            readonly: false,
            template: false,
          },
        },
      });
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: yamlText,
          source_sha256: sha(yamlText),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  const clearAndType = async (locator: import("@playwright/test").Locator, text: string) => {
    await locator.click();
    await locator.press("ControlOrMeta+a");
    await locator.press("Backspace");
    for (const ch of text) {
      await page.keyboard.type(ch);
    }
  };
  const clearOnly = async (locator: import("@playwright/test").Locator) => {
    await locator.click();
    await locator.press("ControlOrMeta+a");
    await locator.press("Backspace");
  };

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const protSection = page.locator('section[aria-label="상시 보호 규칙"]');
  const entrySection = page.locator('section[aria-label="신규 진입 판정"]');
  const ingredients = page.locator('section[aria-label="사용 재료"]');

  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");

  // --- 1. R7-MAJOR-1: Protection fields, integer validation, add_state, positionSizing ---
  await protSection.getByRole("button", { name: /^손절/ }).click();
  await protSection.getByLabel("손절 사용").check();
  const slPct = protSection.getByLabel("손절 폭 (%)");
  await clearOnly(slPct);
  await expect(slPct).toHaveValue("");
  await expect(saveBtn).toBeDisabled();
  await clearAndType(slPct, "2.5");
  await expect(slPct).toHaveValue("2.5");
  await expect(saveBtn).toBeEnabled();

  await protSection.getByLabel("기준").selectOption("atr");
  await clearAndType(protSection.getByLabel("ATR 기간", { exact: true }), "20");
  await clearAndType(protSection.getByLabel("배수", { exact: true }), "2.5");

  await protSection.getByRole("button", { name: /^고점 추적/ }).click();
  await protSection.getByLabel("고점 추적 사용").check();
  await protSection.getByLabel("기준").selectOption("atr");
  await clearAndType(protSection.getByLabel("ATR 배수", { exact: true }), "2.5");

  await protSection.getByRole("button", { name: /^익절/ }).click();
  await protSection.getByLabel("익절 사용").check();
  await protSection.getByLabel("기준").selectOption("r_multiple");
  await clearAndType(protSection.getByLabel("목표 R배수", { exact: true }), "2.5");

  await protSection.getByRole("button", { name: /^강세장 판정/ }).click();
  await protSection.getByLabel("강세장 판정 사용").check();
  const rgRsi = protSection.getByLabel("RSI 기간");
  await clearAndType(rgRsi, "12.75");
  await expect(rgRsi).toHaveValue("12.75");
  await expect(saveBtn).toBeDisabled();
  await clearAndType(rgRsi, "20");
  await clearAndType(protSection.getByLabel("추세 EMA 기간"), "50");
  await expect(saveBtn).toBeEnabled();

  await entrySection.getByRole("button", { name: /진입 비중 · 수량/ }).click();
  const sizingEditor = page.getByTestId("position-sizing-editor");
  await sizingEditor.getByLabel("비중 · 수량 제한 사용").check();
  const sizingVal = sizingEditor.getByLabel(/^값/);
  await clearOnly(sizingVal);
  await expect(saveBtn).toBeDisabled();
  await clearAndType(sizingVal, "25.5");
  await expect(sizingVal).toHaveValue("25.5");
  await expect(saveBtn).toBeEnabled();

  await ingredients.getByRole("button", { name: /변수 추가/ }).click();
  await ingredients.getByLabel(/변수명/).fill("bad_num");
  await ingredients.getByLabel("초기값").fill("abc");
  await ingredients.getByRole("button", { name: "변수 추가", exact: true }).last().click();
  await expect(ingredients.getByTestId("state-var-error")).toContainText("숫자 초기값");
  await ingredients.getByRole("button", { name: "닫기", exact: true }).click();

  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(1);
  expect(putLog[0].status).toBe(200);
  expect(putLog[0].yaml).toMatch(/atr_period:\s*20\b/);
  expect(putLog[0].yaml).toMatch(/atr_multiplier:\s*2\.5\b/);
  expect(putLog[0].yaml).not.toMatch(/atr_period:\s*1420\b/);
  expect(putLog[0].yaml).not.toMatch(/atr_multiplier:\s*22\.5\b/);
  expect(putLog[0].yaml).toMatch(/r_multiple:\s*2\.5\b/);
  expect(putLog[0].yaml).toMatch(/rsi_period:\s*20\b/);
  expect(putLog[0].yaml).toMatch(/trend_period:\s*50\b/);

  // --- 2. R7-MINOR-1: Delayed save / duplicate / restoreVersion / listVersions races ---
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");

  // 2a) A saving (1800ms) -> switch B -> 「계속 편집」 keeps [저장] disabled (처리 중…)
  putDelayById.set("wts_strat_a", 1800);
  await nameInput.fill("WTS A 저장중 유지");
  const putsBefore2a = putLog.length;
  await saveBtn.click();
  const busySaveBtn = page.getByRole("button", { name: "처리 중…", exact: true });
  await expect(busySaveBtn).toBeDisabled();
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "계속 편집", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(busySaveBtn).toBeDisabled();
  await expect.poll(() => putLog.length).toBe(putsBefore2a + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  await expect(saveBtn).toBeEnabled();

  // 2b) A saving (800ms) -> switch B -> 「저장하지 않고 이동」 -> B stays active/delete target, saving B gets 200
  await nameInput.fill("WTS A 저장중 이동");
  const putsBefore2b = putLog.length;
  await saveBtn.click();
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect.poll(() => putLog.length).toBe(putsBefore2b + 1);
  await page.waitForTimeout(150);
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect(switcher).toContainText("현재: WTS 전략 B");
  putDelayById.delete("wts_strat_a");
  await nameInput.fill("WTS 전략 B 정상저장");
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore2b + 2);
  expect(putLog.at(-1)?.id).toBe("wts_strat_b");
  expect(putLog.at(-1)?.status).toBe(200);
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // 2c) A duplicating (800ms) -> switch to B & edit B -> B's unsaved edits survive
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS A 저장중 이동");
  duplicateDelayMs = 800;
  const putsBeforeDup = putLog.length;
  await page.getByRole("button", { name: "복제", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B 정상저장");
  await nameInput.fill("WTS B 복제경합 미저장");
  await expect.poll(() => putLog.length).toBe(putsBeforeDup + 1);
  await page.waitForTimeout(150);
  await expect(nameInput).toHaveValue("WTS B 복제경합 미저장");
  duplicateDelayMs = 0;

  // Discard B edits and switch cleanly to A
  await switcher.selectOption("wts_strat_a");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS A 저장중 이동");

  // 2d) A listVersions (900ms) -> close -> open B -> B's versions stay shown after A finishes
  versionsDelayById.set("wts_strat_a", 900);
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await page.locator("dialog[open]").getByRole("button", { name: "닫기", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B 정상저장");
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await expect(page.locator("dialog[open]")).toContainText("WTS-B버전");
  await page.waitForTimeout(1050);
  await expect(page.locator("dialog[open]")).toContainText("WTS-B버전");
  await expect(page.locator("dialog[open]")).not.toContainText("WTS-A버전");
  await page.locator("dialog[open]").getByRole("button", { name: "닫기", exact: true }).click();
  versionsDelayById.delete("wts_strat_a");

  // 2e) A restoreVersion (800ms) -> close -> open B & edit B -> B's edits survive
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS A 저장중 이동");
  restoreDelayMs = 800;
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await expect(page.locator("dialog[open]")).toContainText("WTS-A버전");
  await page.locator("dialog[open]").getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await page.locator("dialog[open]").getByRole("button", { name: "닫기", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B 정상저장");
  await nameInput.fill("WTS B 복원경합 미저장");
  await page.waitForTimeout(950);
  await expect(nameInput).toHaveValue("WTS B 복원경합 미저장");
  restoreDelayMs = 0;
});

test("R9 (WTS): R8-MINOR-1 비동기 경합/실패 안내·R8-MINOR-2 숨긴 % 전환·R8-MINOR-3 기본크기 .nan 차단·R8-MINOR-4 꺼진 시간규칙·참고 항목", async ({ page }) => {
  test.setTimeout(90_000);
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const stratA = `version: "1.2"
metadata:
  name: WTS 전략 A
  description: R9 WTS A
  tags: []
strategy:
  id: wts_strat_a
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: 100
  exit:
    logic: OR
    conditions: []
risk:
  stop_loss:
    enabled: true
    percent: 5
watch_bot:
  signal_timeframe: 1d
`;
  const stratB = stratA
    .replace("WTS 전략 A", "WTS 전략 B")
    .replace("R9 WTS A", "R9 WTS B")
    .replace("wts_strat_a", "wts_strat_b")
    .replace("value: 100", "value: 200");
  const stratARestored = stratA.replace("percent: 5", "percent: 8").replace("value: 100", "value: 777");
  const stratBullActive = `version: "1.2"
metadata:
  name: WTS 강세장 잔여값 전략
  description: R9 WTS bullPercent check
  tags: []
strategy:
  id: wts_strat_bull
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: 100
  exit:
    logic: OR
    conditions: []
risk:
  trailing_stop:
    enabled: true
    percent: 5
    bull_percent: 8
  regime_guard:
    enabled: true
    bull_floor: 42
    regime_lookback: 10
    rsi_period: 14
    trend_period: 20
watch_bot:
  signal_timeframe: 1d
`;

  const store = new Map<string, string>([
    ["wts_strat_a", stratA],
    ["wts_strat_b", stratB],
    ["wts_strat_bull", stratBullActive],
  ]);
  const putLog: Array<{ id: string; yaml: string; status: number }> = [];
  const deleteLog: string[] = [];
  const putDelayById = new Map<string, number>();
  let duplicateDelayMs = 0;
  let duplicateFail = false;
  let deleteDelayMs = 0;
  let restoreDelayMs = 0;
  let failPutId: string | null = null;
  let restoreCount = 0;

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions/*/restore", async (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/")[3] ?? "");
    if (restoreDelayMs > 0) await new Promise((r) => setTimeout(r, restoreDelayMs));
    restoreCount += 1;
    store.set(id, stratARestored);
    const info = strategyInfoFromYaml(id, stratARestored);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: stratARestored,
          source_sha256: sha(stratARestored),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/strategies/*/versions", (route) =>
    route.fulfill({
      json: {
        success: true,
        data: { versions: [{ version_id: "v_wts_r9_1", saved_at: "2026-12-29 12:00 (WTS-R9버전)", sha256: "a".repeat(64) }] },
      },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "DELETE") {
      if (deleteDelayMs > 0) await new Promise((r) => setTimeout(r, deleteDelayMs));
      deleteLog.push(id);
      store.delete(id);
      return route.fulfill({ status: 200, json: { success: true, data: { id, deleted: true } } });
    }
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string };
      const isDup = id.includes("_copy");
      const delayMs = isDup ? duplicateDelayMs : (putDelayById.get(id) ?? 0);
      if (delayMs > 0) await new Promise((r) => setTimeout(r, delayMs));
      if ((isDup && duplicateFail) || (!isDup && failPutId === id)) {
        putLog.push({ id, yaml: body.yaml_content, status: 503 });
        return route.fulfill({ status: 503, json: { success: false, message: "서버 일시 오류 (503)" } });
      }
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: {
            id,
            storage_id: id,
            name: info.name,
            yaml: body.yaml_content,
            source_sha256: sha(body.yaml_content),
            readonly: false,
            template: false,
          },
        },
      });
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: yamlText,
          source_sha256: sha(yamlText),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  const clearAndType = async (locator: import("@playwright/test").Locator, text: string) => {
    await locator.click();
    await locator.press("ControlOrMeta+a");
    await locator.press("Backspace");
    for (const ch of text) {
      await page.keyboard.type(ch);
    }
  };
  const clearOnly = async (locator: import("@playwright/test").Locator) => {
    await locator.click();
    await locator.press("ControlOrMeta+a");
    await locator.press("Backspace");
  };

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const protSection = page.locator('section[aria-label="상시 보호 규칙"]');
  const exitSection = page.locator('section[aria-label="보유 중 청산 · 분할매매 판정"]');
  const ingredients = page.locator('section[aria-label="사용 재료"]');
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");

  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");

  // --- 1. R8-MINOR-2: clear stop-loss % -> switch to ATR 배수 -> type 2.5 -> saves cleanly with no % error ---
  await protSection.getByRole("button", { name: /^손절/ }).click();
  await clearOnly(protSection.getByLabel("손절 폭 (%)"));
  await expect(saveBtn).toBeDisabled();
  await protSection.getByLabel("기준").selectOption("atr");
  await clearAndType(protSection.getByLabel("배수", { exact: true }), "2.5");
  await expect(saveBtn).toBeEnabled();
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(1);
  expect(putLog[0].status).toBe(200);
  expect(putLog[0].yaml).not.toContain(".nan");
  expect(putLog[0].yaml).toMatch(/atr_multiplier:\s*2\.5\b/);
  expect(putLog[0].yaml).not.toMatch(/stop_loss:[\s\S]*?percent:/);

  // --- 2. R8-MINOR-3: trading scale_out -> clear value -> switch to 전략 기본 크기 -> value hidden -> save (0 .nan) -> re-open unlocked in graph mode ---
  await page.getByRole("button", { name: /\+ 아니면 \(ELSE IF\) 분기 추가/ }).first().click();
  await page.getByLabel("보조 조건 (선택)").fill("close > open");
  await page.getByRole("button", { name: "분기 추가", exact: true }).click();
  await exitSection.getByRole("button", { name: /\+ 추가매수 · 분할매도/ }).click();
  await exitSection.getByRole("button", { name: "조건 추가", exact: true }).last().click();
  await exitSection.getByLabel("분할매매 행동").selectOption("scale_out");
  await clearOnly(exitSection.getByLabel("값", { exact: true }));
  await expect(saveBtn).toBeDisabled();
  await exitSection.getByLabel("비중 기준").selectOption("strategy_default");
  await expect(exitSection.getByLabel("값", { exact: true })).toHaveCount(0);
  await expect(exitSection).toContainText("분할매도 (기본 크기)");
  await exitSection.getByRole("button", { name: "완료", exact: true }).click();
  await expect(saveBtn).toBeEnabled();
  const putsBeforeMinor3 = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBeforeMinor3 + 1);
  expect(putLog.at(-1)?.yaml).not.toContain(".nan");
  expect(putLog.at(-1)?.yaml).not.toContain("sizing_value");
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");
  await expect(page.getByTestId("foreign-graph-warning")).toHaveCount(0);

  // --- 3. R8-MINOR-4: enable 시간 청산 -> type 25:99 -> disable 시간 청산 -> saves cleanly without 25:99 ---
  await protSection.getByRole("button", { name: /시간 청산/ }).click();
  await protSection.getByLabel("시간 청산 사용").check();
  await protSection.getByLabel("강제 청산 시각 (HH:MM)").fill("25:99");
  await expect(saveBtn).toBeDisabled();
  await protSection.getByLabel("시간 청산 사용").uncheck();
  await expect(saveBtn).toBeEnabled();
  const putsBeforeMinor4 = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBeforeMinor4 + 1);
  expect(putLog.at(-1)?.yaml).not.toContain("25:99");

  // --- 4. 참고: Ultimate Oscillator period1 2.5 blocked; failed save does NOT leak into deleteDialog; disabled 강세장 판정 leftover bullPercent & no raw RISK_FIELD_INVALID ---
  await ingredients.getByRole("button", { name: /지표 추가/ }).click();
  await ingredients.getByLabel("지표 검색").fill("ultosc");
  await ingredients.getByRole("button", { name: "추가", exact: true }).click();
  await ingredients.getByRole("button", { name: /궁극 오실레이터/ }).first().click();
  const p1Input = ingredients.getByLabel("period1", { exact: true });
  await clearAndType(p1Input, "2.5");
  await expect(saveBtn).toBeDisabled();
  await expect(page.getByTestId("strategy-build-error")).toContainText("정수로");
  await clearAndType(p1Input, "7");
  await expect(saveBtn).toBeEnabled();
  await ingredients.getByRole("button", { name: "완료", exact: true }).click();
  const putsBeforeFailLeak = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBeforeFailLeak + 1);

  failPutId = "wts_strat_a";
  await nameInput.fill("WTS A 실패누출검사");
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBeforeFailLeak + 2);
  await expect(page.getByRole("alert").filter({ hasText: "503" })).toBeVisible();
  failPutId = null;
  await page.getByRole("button", { name: "삭제", exact: true }).click();
  const openDelDlg = page.locator("dialog[open]");
  await expect(openDelDlg).toContainText("전략 삭제 확인");
  await expect(openDelDlg.getByTestId("dialog-save-error")).toHaveCount(0);
  await openDelDlg.getByRole("button", { name: "취소", exact: true }).click();

  await switcher.selectOption("wts_strat_bull");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS 강세장 잔여값 전략");
  await protSection.getByRole("button", { name: /^고점 추적/ }).click();
  const bullPctInput = protSection.getByLabel(/강세장 추적 폭/);
  await expect(bullPctInput).toHaveValue("8");
  await clearAndType(bullPctInput, "-5");
  await expect(protSection.getByRole("alert")).toBeVisible();
  await expect(protSection.getByRole("alert")).not.toContainText("RISK_FIELD_INVALID");
  await expect(saveBtn).toBeDisabled();
  await protSection.getByRole("button", { name: /^강세장 판정/ }).click();
  await protSection.getByLabel("강세장 판정 사용").uncheck();
  await expect(saveBtn).toBeEnabled();
  await saveBtn.click();
  await expect.poll(() => putLog.at(-1)?.id).toBe("wts_strat_bull");
  expect(putLog.at(-1)?.yaml).not.toContain("bull_percent");
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- 5. R8-MINOR-1: All 7 async race & background error notification scenarios ---
  store.set("wts_strat_a", stratA);
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");

  // (5a) Slow duplicate A -> clear ATR multiplier -> duplicate finishes -> type 2.5 -> stays 2.5 (NOT 22.5)
  await protSection.getByRole("button", { name: /^손절/ }).click();
  await protSection.getByLabel("기준").selectOption("atr");
  await saveBtn.click();
  await expect.poll(() => putLog.at(-1)?.id).toBe("wts_strat_a");
  duplicateDelayMs = 800;
  const putsBeforeDupRace = putLog.length;
  await page.getByRole("button", { name: "복제", exact: true }).click();
  const atrMultInput = protSection.getByLabel("배수", { exact: true });
  await clearOnly(atrMultInput);
  await expect(atrMultInput).toHaveValue("");
  await expect.poll(() => putLog.length).toBe(putsBeforeDupRace + 1);
  await page.waitForTimeout(150);
  await expect(atrMultInput).toHaveValue("");
  for (const ch of "2.5") {
    await page.keyboard.type(ch);
  }
  await expect(atrMultInput).toHaveValue("2.5");
  duplicateDelayMs = 0;

  store.set("wts_strat_a", stratA);
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");

  // (5b) Slow restoreVersion A -> close dialog -> clear stop-loss % -> restore finishes -> cleared state preserved
  restoreDelayMs = 800;
  const restoresBefore = restoreCount;
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await expect(page.locator("dialog[open]")).toContainText("WTS-R9버전");
  await page.locator("dialog[open]").getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await page.locator("dialog[open]").getByRole("button", { name: "닫기", exact: true }).click();
  const slPctRestore = protSection.getByLabel("손절 폭 (%)");
  if ((await slPctRestore.count()) === 0) {
    await protSection.getByRole("button", { name: /^손절/ }).click();
  }
  await clearOnly(slPctRestore);
  await expect(slPctRestore).toHaveValue("");
  await expect.poll(() => restoreCount).toBe(restoresBefore + 1);
  await page.waitForTimeout(150);
  await expect(slPctRestore).toHaveValue("");
  await expect(saveBtn).toBeDisabled();
  restoreDelayMs = 0;

  store.set("wts_strat_a", stratA);
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");

  // (5c) Slow 「저장 후 이동」 A -> 「계속 편집」 -> edit A more -> no jump to B and A's new edits stay intact
  putDelayById.set("wts_strat_a", 800);
  await nameInput.fill("WTS A 1차수정");
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  const putsBeforeSaveMoveCancel = putLog.length;
  await dirtyDlg.getByRole("button", { name: "저장 후 이동", exact: true }).click();
  await dirtyDlg.getByRole("button", { name: "계속 편집", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await nameInput.fill("WTS A 2차추가수정");
  await expect.poll(() => putLog.length).toBe(putsBeforeSaveMoveCancel + 1);
  await page.waitForTimeout(200);
  await expect(nameInput).toHaveValue("WTS A 2차추가수정");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();

  // (5d) Slow 「저장 후 이동」 A -> 「저장하지 않고 이동」 -> edit B -> no reload of B and B's edits stay intact
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  const putsBeforeSaveMoveDiscard = putLog.length;
  await dirtyDlg.getByRole("button", { name: "저장 후 이동", exact: true }).click();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await nameInput.fill("WTS B 이동후수정");
  await expect.poll(() => putLog.length).toBe(putsBeforeSaveMoveDiscard + 1);
  await page.waitForTimeout(200);
  await expect(nameInput).toHaveValue("WTS B 이동후수정");
  putDelayById.delete("wts_strat_a");

  store.set("wts_strat_a", stratA);
  await switcher.selectOption("wts_strat_a");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS 전략 A");

  // (5e) Slow duplicate A -> switch to B -> duplicate fails (503) -> error banner naming A is shown
  duplicateDelayMs = 600;
  duplicateFail = true;
  const putsBeforeDupFail = putLog.length;
  await page.getByRole("button", { name: "복제", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect.poll(() => putLog.length).toBe(putsBeforeDupFail + 1);
  await expect(page.getByRole("alert").filter({ hasText: /WTS 전략 A.*복제에 실패/ })).toBeVisible();
  duplicateDelayMs = 0;
  duplicateFail = false;

  // (5f) Slow save A -> 「저장하지 않고 이동」 to B -> save fails (503) -> error banner naming A is shown
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");
  putDelayById.set("wts_strat_a", 600);
  failPutId = "wts_strat_a";
  await nameInput.fill("WTS A 저장실패알림");
  const putsBeforeSaveFail = putLog.length;
  await saveBtn.click();
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect.poll(() => putLog.length).toBe(putsBeforeSaveFail + 1);
  await expect(page.getByRole("alert").filter({ hasText: /WTS A 저장실패알림.*저장에 실패/ })).toBeVisible();
  putDelayById.delete("wts_strat_a");
  failPutId = null;

  // (5g) Slow delete A -> cancel -> switch to B & edit B -> B's edits stay intact after delete finishes
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");
  deleteDelayMs = 800;
  await page.getByRole("button", { name: "삭제", exact: true }).click();
  const delDlg = page.locator("dialog[open]");
  await expect(delDlg).toContainText("전략 삭제 확인");
  await delDlg.getByRole("button", { name: "삭제", exact: true }).click();
  await delDlg.getByRole("button", { name: "취소", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await nameInput.fill("WTS B 삭제경합 미저장");
  await expect.poll(() => deleteLog.length).toBe(1);
  await page.waitForTimeout(200);
  await expect(nameInput).toHaveValue("WTS B 삭제경합 미저장");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();
  deleteDelayMs = 0;
});

test("R10 (WTS): R9-MINOR-2 선행 503 4종 bgError 유지·참고 복원 중 수정 즉시 200 저장", async ({ page }) => {
  test.setTimeout(90_000);
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const stratA = `version: "1.2"
metadata:
  name: WTS 전략 A
  description: R10 WTS A
  tags: []
strategy:
  id: wts_strat_a
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: 100
  exit:
    logic: OR
    conditions: []
risk:
  stop_loss:
    enabled: true
    percent: 5
watch_bot:
  signal_timeframe: 1d
`;
  const stratB = stratA
    .replace("WTS 전략 A", "WTS 전략 B")
    .replace("R10 WTS A", "R10 WTS B")
    .replace("wts_strat_a", "wts_strat_b")
    .replace("value: 100", "value: 200");
  const stratARestored = stratA.replace("percent: 5", "percent: 8").replace("value: 100", "value: 777");

  const store = new Map<string, string>([
    ["wts_strat_a", stratA],
    ["wts_strat_b", stratB],
  ]);
  const putLog: Array<{ id: string; yaml: string; status: number }> = [];
  const deleteLog: Array<{ id: string; status: number }> = [];
  const putDelayById = new Map<string, number>();
  const getDelayById = new Map<string, number>();
  let duplicateDelayMs = 0;
  let duplicateFail = false;
  let deleteDelayMs = 0;
  let deleteFail = false;
  let restoreDelayMs = 0;
  let restoreFail = false;
  let failPutId: string | null = null;
  let restoreCount = 0;

  let getBStartedResolve: (() => void) | null = null;
  let getBStartedPromise: Promise<void> | null = null;
  let mutationFailedResolve: (() => void) | null = null;
  let mutationFailedPromise: Promise<void> | null = null;
  const armPreOpenRace = () => {
    getBStartedPromise = new Promise<void>((resolve) => {
      getBStartedResolve = resolve;
    });
    mutationFailedPromise = new Promise<void>((resolve) => {
      mutationFailedResolve = resolve;
    });
  };
  const disarmPreOpenRace = () => {
    getBStartedResolve = null;
    getBStartedPromise = null;
    mutationFailedResolve = null;
    mutationFailedPromise = null;
  };
  const waitWithTimeout = (p: Promise<void> | null, ms: number) =>
    p ? Promise.race([p, new Promise<void>((r) => setTimeout(r, ms))]) : Promise.resolve();

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions/*/restore", async (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/")[3] ?? "");
    if (restoreFail && getBStartedPromise) {
      await waitWithTimeout(getBStartedPromise, 3000);
    }
    if (restoreDelayMs > 0) await new Promise((r) => setTimeout(r, restoreDelayMs));
    if (restoreFail) {
      mutationFailedResolve?.();
      return route.fulfill({ status: 503, json: { success: false, message: "서버 일시 오류 (503)" } });
    }
    restoreCount += 1;
    store.set(id, stratARestored);
    const info = strategyInfoFromYaml(id, stratARestored);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: stratARestored,
          source_sha256: sha(stratARestored),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/strategies/*/versions", (route) =>
    route.fulfill({
      json: {
        success: true,
        data: { versions: [{ version_id: "v_wts_r10_1", saved_at: "2026-12-30 01:00 (WTS-R10버전)", sha256: "a".repeat(64) }] },
      },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "DELETE") {
      if (deleteFail && getBStartedPromise) {
        await waitWithTimeout(getBStartedPromise, 3000);
      }
      if (deleteDelayMs > 0) await new Promise((r) => setTimeout(r, deleteDelayMs));
      if (deleteFail) {
        deleteLog.push({ id, status: 503 });
        mutationFailedResolve?.();
        return route.fulfill({ status: 503, json: { success: false, message: "서버 일시 오류 (503)" } });
      }
      deleteLog.push({ id, status: 200 });
      store.delete(id);
      return route.fulfill({ status: 200, json: { success: true, data: { id, deleted: true } } });
    }
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string; expected_sha256?: string | null };
      const isDup = id.includes("_copy");
      const shouldFail = (isDup && duplicateFail) || (!isDup && failPutId === id);
      if (shouldFail && getBStartedPromise) {
        await waitWithTimeout(getBStartedPromise, 3000);
      }
      const delayMs = isDup ? duplicateDelayMs : (putDelayById.get(id) ?? 0);
      if (delayMs > 0) await new Promise((r) => setTimeout(r, delayMs));
      if (shouldFail) {
        putLog.push({ id, yaml: body.yaml_content, status: 503 });
        mutationFailedResolve?.();
        return route.fulfill({ status: 503, json: { success: false, message: "서버 일시 오류 (503)" } });
      }
      const existing = store.get(id);
      if (existing && body.expected_sha256 && body.expected_sha256 !== sha(existing)) {
        putLog.push({ id, yaml: body.yaml_content, status: 409 });
        return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
      }
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: {
            id,
            storage_id: id,
            name: info.name,
            yaml: body.yaml_content,
            source_sha256: sha(body.yaml_content),
            readonly: false,
            template: false,
          },
        },
      });
    }
    if (id === "wts_strat_b" && getBStartedResolve) {
      getBStartedResolve();
    }
    const gDelay = getDelayById.get(id) ?? 0;
    if (id === "wts_strat_b" && mutationFailedPromise) {
      await waitWithTimeout(mutationFailedPromise, 3000);
      await new Promise((r) => setTimeout(r, Math.max(gDelay, 200)));
    } else if (gDelay > 0) {
      await new Promise((r) => setTimeout(r, gDelay));
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: yamlText,
          source_sha256: sha(yamlText),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");
  const bgErrBanner = page.getByTestId("strategy-bg-error");

  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");

  // --- 1. R9-MINOR-2: Pre-open 503 race for all 4 mutations (save, duplicate, restoreVersion, delete) ---
  getDelayById.set("wts_strat_b", 500);

  // (1a) save pre-open 503
  armPreOpenRace();
  putDelayById.set("wts_strat_a", 150);
  failPutId = "wts_strat_a";
  await nameInput.fill("WTS A 선행저장실패");
  const putsBefore1a = putLog.length;
  await saveBtn.click();
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect.poll(() => putLog.length).toBe(putsBefore1a + 1);
  expect(putLog.at(-1)?.status).toBe(503);
  await expect(bgErrBanner).toBeVisible();
  await expect(bgErrBanner).toHaveAttribute("role", "alert");
  await expect(bgErrBanner).toContainText("WTS A 선행저장실패");
  await expect(bgErrBanner).toContainText("저장에 실패");
  await bgErrBanner.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(bgErrBanner).toHaveCount(0);
  putDelayById.delete("wts_strat_a");
  failPutId = null;
  disarmPreOpenRace();

  // (1b) duplicate pre-open 503
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");
  armPreOpenRace();
  duplicateDelayMs = 150;
  duplicateFail = true;
  const putsBefore1b = putLog.length;
  await page.getByRole("button", { name: "복제", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect.poll(() => putLog.length).toBe(putsBefore1b + 1);
  expect(putLog.at(-1)?.status).toBe(503);
  await expect(bgErrBanner).toBeVisible();
  await expect(bgErrBanner).toHaveAttribute("role", "alert");
  await expect(bgErrBanner).toContainText("WTS 전략 A");
  await expect(bgErrBanner).toContainText("복제에 실패");
  await bgErrBanner.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(bgErrBanner).toHaveCount(0);
  duplicateDelayMs = 0;
  duplicateFail = false;
  disarmPreOpenRace();

  // (1c) restoreVersion pre-open 503
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");
  armPreOpenRace();
  restoreDelayMs = 150;
  restoreFail = true;
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await expect(page.locator("dialog[open]")).toContainText("WTS-R10버전");
  await page.locator("dialog[open]").getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await page.locator("dialog[open]").getByRole("button", { name: "닫기", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect(bgErrBanner).toBeVisible();
  await expect(bgErrBanner).toHaveAttribute("role", "alert");
  await expect(bgErrBanner).toContainText("WTS 전략 A");
  await expect(bgErrBanner).toContainText("버전 복원에 실패");
  await bgErrBanner.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(bgErrBanner).toHaveCount(0);
  restoreDelayMs = 0;
  restoreFail = false;
  disarmPreOpenRace();

  // (1d) delete pre-open 503
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");
  armPreOpenRace();
  deleteDelayMs = 150;
  deleteFail = true;
  const delsBefore1d = deleteLog.length;
  await page.getByRole("button", { name: "삭제", exact: true }).click();
  const delDlg = page.locator("dialog[open]");
  await expect(delDlg).toContainText("전략 삭제 확인");
  await delDlg.getByRole("button", { name: "삭제", exact: true }).click();
  await delDlg.getByRole("button", { name: "취소", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect.poll(() => deleteLog.length).toBe(delsBefore1d + 1);
  expect(deleteLog.at(-1)?.status).toBe(503);
  await expect(bgErrBanner).toBeVisible();
  await expect(bgErrBanner).toHaveAttribute("role", "alert");
  await expect(bgErrBanner).toContainText("WTS 전략 A");
  await expect(bgErrBanner).toContainText("삭제에 실패");
  await bgErrBanner.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(bgErrBanner).toHaveCount(0);
  deleteDelayMs = 0;
  deleteFail = false;
  disarmPreOpenRace();
  getDelayById.delete("wts_strat_b");

  // --- 2. R9 참고: Slow restoreVersion on A -> close YAML dialog & edit A -> restore finishes -> edit kept & [저장] returns 200 OK (zero 409!) ---
  await switcher.selectOption("wts_strat_a");
  await expect(nameInput).toHaveValue("WTS 전략 A");
  restoreDelayMs = 700;
  const restoresBefore2 = restoreCount;
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await expect(page.locator("dialog[open]")).toContainText("WTS-R10버전");
  await page.locator("dialog[open]").getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await page.locator("dialog[open]").getByRole("button", { name: "닫기", exact: true }).click();
  await nameInput.fill("WTS A 복원중수정 즉시저장");
  await expect.poll(() => restoreCount).toBe(restoresBefore2 + 1);
  await page.waitForTimeout(150);
  await expect(nameInput).toHaveValue("WTS A 복원중수정 즉시저장");
  await expect(saveBtn).toBeEnabled();
  restoreDelayMs = 0;

  const putsBefore2 = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore2 + 1);
  expect(putLog.at(-1)?.id).toBe("wts_strat_a");
  expect(putLog.at(-1)?.status).toBe(200);
  expect(putLog.at(-1)?.yaml).toContain("WTS A 복원중수정 즉시저장");
});

test("R11 (WTS): R10-MINOR-1 삭제 중 B 열기 보존·R10-MINOR-2 A→B→A 삭제 처리·참고 2 무수정 복원 200 저장", async ({ page }) => {
  test.setTimeout(90_000);
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const makeYaml = (id: string, name: string, value: number, stopPct = 5) => `version: "1.2"
metadata:
  name: ${name}
  description: R11 WTS ${id}
  tags: []
strategy:
  id: ${id}
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: ${value}
  exit:
    logic: OR
    conditions: []
risk:
  stop_loss:
    enabled: true
    percent: ${stopPct}
watch_bot:
  signal_timeframe: 1d
`;

  const store = new Map<string, string>([
    ["wts_m1", makeYaml("wts_m1", "WTS 툴바M1", 101)],
    ["wts_m2a", makeYaml("wts_m2a", "WTS 툴바M2A", 102)],
    ["wts_m2b", makeYaml("wts_m2b", "WTS 툴바M2B", 103)],
    ["wts_ref2", makeYaml("wts_ref2", "WTS 복원무수정", 104, 5)],
    ["wts_strat_b", makeYaml("wts_strat_b", "WTS 전략 B", 200)],
  ]);
  const wtsRef2Restored = makeYaml("wts_ref2", "WTS 복원무수정 복원본", 777, 8);

  const putLog: Array<{ id: string; yaml: string; status: number }> = [];
  const deleteLog: Array<{ id: string; status: number }> = [];
  const eventOrder: string[] = [];

  // Barrier 1: DELETE A completes BEFORE GET B resolves (R10-MINOR-1)
  let m1TargetDeleteId: string | null = null;
  let m1GetBStartedResolve: (() => void) | null = null;
  let m1GetBStartedPromise: Promise<void> | null = null;
  let m1DeleteCompletedResolve: (() => void) | null = null;
  let m1DeleteCompletedPromise: Promise<void> | null = null;
  const armM1Barrier = (deleteId: string) => {
    eventOrder.length = 0;
    m1TargetDeleteId = deleteId;
    m1GetBStartedPromise = new Promise<void>((r) => { m1GetBStartedResolve = r; });
    m1DeleteCompletedPromise = new Promise<void>((r) => { m1DeleteCompletedResolve = r; });
  };
  const disarmM1Barrier = () => {
    m1TargetDeleteId = null;
    m1GetBStartedResolve = null;
    m1GetBStartedPromise = null;
    m1DeleteCompletedResolve = null;
    m1DeleteCompletedPromise = null;
  };

  // Barrier 2: Manual hold gate for DELETE A (R10-MINOR-2)
  let holdDeleteId: string | null = null;
  let deleteArrivedId: string | null = null;
  let releaseDeleteResolve: (() => void) | null = null;
  let holdDeletePromise: Promise<void> | null = null;
  const armHoldDelete = (id: string) => {
    holdDeleteId = id;
    deleteArrivedId = null;
    holdDeletePromise = new Promise<void>((r) => { releaseDeleteResolve = r; });
  };
  const releaseHoldDelete = () => {
    releaseDeleteResolve?.();
    holdDeleteId = null;
    releaseDeleteResolve = null;
    holdDeletePromise = null;
  };

  // Barrier 3: Manual hold gate for restoreVersion (R10 참고 2)
  let holdRestore = false;
  let restoreArrived = false;
  let releaseRestoreResolve: (() => void) | null = null;
  let holdRestorePromise: Promise<void> | null = null;
  let restoreCount = 0;
  const armHoldRestore = () => {
    holdRestore = true;
    restoreArrived = false;
    holdRestorePromise = new Promise<void>((r) => { releaseRestoreResolve = r; });
  };
  const releaseHoldRestore = () => {
    releaseRestoreResolve?.();
    holdRestore = false;
    releaseRestoreResolve = null;
    holdRestorePromise = null;
  };

  const waitWithTimeout = (p: Promise<void> | null, ms: number) =>
    p ? Promise.race([p, new Promise<void>((r) => setTimeout(r, ms))]) : Promise.resolve();

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions/*/restore", async (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/")[3] ?? "");
    if (holdRestore) {
      restoreArrived = true;
      await waitWithTimeout(holdRestorePromise, 5000);
    }
    restoreCount += 1;
    store.set(id, wtsRef2Restored);
    const info = strategyInfoFromYaml(id, wtsRef2Restored);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: wtsRef2Restored,
          source_sha256: sha(wtsRef2Restored),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/strategies/*/versions", (route) =>
    route.fulfill({
      json: {
        success: true,
        data: { versions: [{ version_id: "v_wts_r11_1", saved_at: "2026-12-30 02:00 (WTS-R11버전)", sha256: "b".repeat(64) }] },
      },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "DELETE") {
      if (m1TargetDeleteId === id && m1GetBStartedPromise) {
        await waitWithTimeout(m1GetBStartedPromise, 5000);
      }
      if (holdDeleteId === id && holdDeletePromise) {
        deleteArrivedId = id;
        await waitWithTimeout(holdDeletePromise, 8000);
      }
      deleteLog.push({ id, status: 200 });
      store.delete(id);
      eventOrder.push(`DELETE_${id}_SENT`);
      if (m1TargetDeleteId === id) {
        m1DeleteCompletedResolve?.();
      }
      return route.fulfill({ status: 200, json: { success: true, data: { id, deleted: true } } });
    }
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string; expected_sha256?: string | null };
      const existing = store.get(id);
      if (existing && body.expected_sha256 && body.expected_sha256 !== sha(existing)) {
        putLog.push({ id, yaml: body.yaml_content, status: 409 });
        return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
      }
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: {
            id,
            storage_id: id,
            name: info.name,
            yaml: body.yaml_content,
            source_sha256: sha(body.yaml_content),
            readonly: false,
            template: false,
          },
        },
      });
    }
    if (id === "wts_strat_b" && m1GetBStartedResolve) {
      m1GetBStartedResolve();
      await waitWithTimeout(m1DeleteCompletedPromise, 5000);
      await new Promise((r) => setTimeout(r, 350));
      eventOrder.push("GET_B_SENT");
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: yamlText,
          source_sha256: sha(yamlText),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const currentOptionText = () => switcher.locator('option[value=""]').textContent();

  // --- 1. R10-MINOR-1: Toolbar DELETE A completes BEFORE GET B resolves -> B opens cleanly (NOT blank "새 전략") ---
  await switcher.selectOption("wts_m1");
  await expect(nameInput).toHaveValue("WTS 툴바M1");
  armM1Barrier("wts_m1");
  await page.getByRole("button", { name: "삭제", exact: true }).click();
  const delDlg1 = page.locator("dialog[open]");
  await expect(delDlg1).toContainText("전략 삭제 확인");
  await delDlg1.getByRole("button", { name: "삭제", exact: true }).click();
  await delDlg1.getByRole("button", { name: "취소", exact: true }).click();
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect.poll(currentOptionText).toBe("현재: WTS 전략 B");
  expect(eventOrder).toEqual(["DELETE_wts_m1_SENT", "GET_B_SENT"]);
  disarmM1Barrier();

  // --- 2a. R10-MINOR-2 (no edits after A->B->A): resets to blank starter ---
  await switcher.selectOption("wts_m2a");
  await expect(nameInput).toHaveValue("WTS 툴바M2A");
  armHoldDelete("wts_m2a");
  await page.getByRole("button", { name: "삭제", exact: true }).click();
  const delDlg2a = page.locator("dialog[open]");
  await delDlg2a.getByRole("button", { name: "삭제", exact: true }).click();
  await delDlg2a.getByRole("button", { name: "취소", exact: true }).click();
  await expect.poll(() => deleteArrivedId).toBe("wts_m2a");
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await switcher.selectOption("wts_m2a");
  await expect(nameInput).toHaveValue("WTS 툴바M2A");
  await expect.poll(currentOptionText).toBe("현재: WTS 툴바M2A");
  releaseHoldDelete();
  await expect.poll(currentOptionText).toBe("새 전략 (미저장)");
  await expect(nameInput).toHaveValue("새 전략");
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- 2b. R10-MINOR-2 (edited after A->B->A): detaches as unsaved draft -> [저장] 200 OK (zero 409) ---
  await switcher.selectOption("wts_m2b");
  await expect(nameInput).toHaveValue("WTS 툴바M2B");
  armHoldDelete("wts_m2b");
  await page.getByRole("button", { name: "삭제", exact: true }).click();
  const delDlg2b = page.locator("dialog[open]");
  await delDlg2b.getByRole("button", { name: "삭제", exact: true }).click();
  await delDlg2b.getByRole("button", { name: "취소", exact: true }).click();
  await expect.poll(() => deleteArrivedId).toBe("wts_m2b");
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await switcher.selectOption("wts_m2b");
  await expect(nameInput).toHaveValue("WTS 툴바M2B");
  await nameInput.fill("WTS 툴바M2B 재열기수정");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();
  releaseHoldDelete();
  await expect.poll(currentOptionText).toBe("새 전략 (미저장)");
  await expect(nameInput).toHaveValue("WTS 툴바M2B 재열기수정");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();
  const putsBefore2b = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore2b + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  expect(putLog.at(-1)?.yaml).toContain("WTS 툴바M2B 재열기수정");
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- 3. R10 참고 2: Slow restoreVersion on A -> close YAML dialog, open & close "+ 새 전략 / 템플릿" without editing A -> restore finishes -> restored applied & edit + [저장] 200 OK (zero 409) ---
  await switcher.selectOption("wts_ref2");
  await expect(nameInput).toHaveValue("WTS 복원무수정");
  armHoldRestore();
  const restoresBefore3 = restoreCount;
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await expect(page.locator("dialog[open]")).toContainText("WTS-R11버전");
  await page.locator("dialog[open]").getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await expect.poll(() => restoreArrived).toBe(true);
  await page.locator("dialog[open]").getByRole("button", { name: "닫기", exact: true }).click();
  await expect(page.locator("dialog[open]")).toHaveCount(0);

  await page.getByRole("button", { name: /새 전략 \/ 템플릿/ }).click();
  const tplDlg = page.locator("dialog[open]");
  await expect(tplDlg).toContainText("새 전략 / 템플릿 선택");
  await tplDlg.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(page.locator("dialog[open]")).toHaveCount(0);

  releaseHoldRestore();
  await expect.poll(() => restoreCount).toBe(restoresBefore3 + 1);
  await expect(nameInput).toHaveValue("WTS 복원무수정 복원본");
  await expect(page.getByRole("status").filter({ hasText: "선택한 버전으로 복원했습니다" })).toBeVisible();

  await nameInput.fill("WTS 복원무수정 복원후저장");
  const putsBefore3 = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore3 + 1);
  expect(putLog.at(-1)?.id).toBe("wts_ref2");
  expect(putLog.at(-1)?.status).toBe(200);
  expect(putLog.at(-1)?.yaml).toContain("WTS 복원무수정 복원후저장");
  expect(putLog.at(-1)?.yaml).toMatch(/percent:\s*8\b/);
});

test("R12 (WTS): 참고 1 지연 저장 덮어쓰기 경고·참고 2 복원 후 B 503 clean 유지", async ({ page }) => {
  test.setTimeout(90_000);
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const makeYaml = (id: string, name: string, value: number, stopPct = 5) => `version: "1.2"
metadata:
  name: ${name}
  description: R12 WTS ${id}
  tags: []
strategy:
  id: ${id}
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: ${value}
  exit:
    logic: OR
    conditions: []
risk:
  stop_loss:
    enabled: true
    percent: ${stopPct}
watch_bot:
  signal_timeframe: 1d
`;

  const store = new Map<string, string>([
    ["wts_ref1", makeYaml("wts_ref1", "WTS 저장참고1", 101, 5)],
    ["wts_ref2", makeYaml("wts_ref2", "WTS 복원참고2", 102, 5)],
    ["wts_strat_b", makeYaml("wts_strat_b", "WTS 전략 B", 200, 5)],
  ]);
  const wtsRef2Restored = makeYaml("wts_ref2", "WTS 복원참고2 복원본", 777, 8);

  const putLog: Array<{ id: string; yaml: string; status: number }> = [];
  const eventOrder: string[] = [];

  // Barrier 1: Manual hold gate for PUT (R11 참고 1)
  let holdPutId: string | null = null;
  let putArrivedId: string | null = null;
  let releasePutResolve: (() => void) | null = null;
  let holdPutPromise: Promise<void> | null = null;
  const armHoldPut = (id: string) => {
    holdPutId = id;
    putArrivedId = null;
    holdPutPromise = new Promise<void>((r) => { releasePutResolve = r; });
  };
  const releaseHoldPut = () => {
    releasePutResolve?.();
    holdPutId = null;
    releasePutResolve = null;
    holdPutPromise = null;
  };

  // Barrier 2: Manual hold gate for restoreVersion (R11 참고 2)
  let holdRestore = false;
  let restoreArrived = false;
  let releaseRestoreResolve: (() => void) | null = null;
  let holdRestorePromise: Promise<void> | null = null;
  let restoreCount = 0;
  const armHoldRestore = () => {
    holdRestore = true;
    restoreArrived = false;
    holdRestorePromise = new Promise<void>((r) => { releaseRestoreResolve = r; });
  };
  const releaseHoldRestore = () => {
    releaseRestoreResolve?.();
    holdRestore = false;
    releaseRestoreResolve = null;
    holdRestorePromise = null;
  };

  // Barrier 3: Manual hold gate for GET B failing with 503 AFTER restore completes (R11 참고 2)
  let holdGetBFailId: string | null = null;
  let getBFailArrived = false;
  let getBFailDone = false;
  let releaseGetBFailResolve: (() => void) | null = null;
  let holdGetBFailPromise: Promise<void> | null = null;
  const armHoldGetBFail = (id: string) => {
    holdGetBFailId = id;
    getBFailArrived = false;
    getBFailDone = false;
    holdGetBFailPromise = new Promise<void>((r) => { releaseGetBFailResolve = r; });
  };
  const releaseHoldGetBFail = () => {
    releaseGetBFailResolve?.();
    holdGetBFailId = null;
    releaseGetBFailResolve = null;
    holdGetBFailPromise = null;
  };

  const waitWithTimeout = (p: Promise<void> | null, ms: number) =>
    p ? Promise.race([p, new Promise<void>((r) => setTimeout(r, ms))]) : Promise.resolve();

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions/*/restore", async (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/")[3] ?? "");
    if (holdRestore) {
      restoreArrived = true;
      await waitWithTimeout(holdRestorePromise, 8000);
    }
    restoreCount += 1;
    store.set(id, wtsRef2Restored);
    eventOrder.push("RESTORE_SENT");
    const info = strategyInfoFromYaml(id, wtsRef2Restored);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: wtsRef2Restored,
          source_sha256: sha(wtsRef2Restored),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/strategies/*/versions", (route) =>
    route.fulfill({
      json: {
        success: true,
        data: { versions: [{ version_id: "v_wts_r12_1", saved_at: "2026-12-30 03:00 (WTS-R12버전)", sha256: "c".repeat(64) }] },
      },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string; expected_sha256?: string | null };
      if (holdPutId === id && holdPutPromise) {
        putArrivedId = id;
        await waitWithTimeout(holdPutPromise, 8000);
      }
      const existing = store.get(id);
      if (existing && body.expected_sha256 && body.expected_sha256 !== sha(existing)) {
        putLog.push({ id, yaml: body.yaml_content, status: 409 });
        return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
      }
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: {
            id,
            storage_id: id,
            name: info.name,
            yaml: body.yaml_content,
            source_sha256: sha(body.yaml_content),
            readonly: false,
            template: false,
          },
        },
      });
    }
    if (holdGetBFailId === id && holdGetBFailPromise) {
      getBFailArrived = true;
      await waitWithTimeout(holdGetBFailPromise, 8000);
      getBFailDone = true;
      eventOrder.push("GET_B_503_SENT");
      return route.fulfill({ status: 503, json: { success: false, message: "WTS B 조회 일시 오류 (503)" } });
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: yamlText,
          source_sha256: sha(yamlText),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");

  // --- ① R11 참고 1: Delayed save(A) -> move to B -> reopen A (pre-save) & edit stop-loss % -> first save completes -> overwrite warning notice shown ---
  await switcher.selectOption("wts_ref1");
  await expect(nameInput).toHaveValue("WTS 저장참고1");
  armHoldPut("wts_ref1");
  const putsBefore1 = putLog.length;
  await nameInput.fill("WTS 저장참고1 이름변경");
  await saveBtn.click();
  await expect.poll(() => putArrivedId).toBe("wts_ref1");

  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  await switcher.selectOption("wts_ref1");
  await expect(nameInput).toHaveValue("WTS 저장참고1");
  await page.getByRole("button", { name: "손절 5%", exact: true }).click();
  await page.getByLabel("손절 폭 (%)").fill("7");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();

  releaseHoldPut();
  await expect.poll(() => putLog.length).toBe(putsBefore1 + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  const overwriteNotice = page.getByRole("status").filter({ hasText: "앞서 요청한 저장이 서버에 반영" });
  await expect(overwriteNotice).toBeVisible();
  await expect(overwriteNotice).toContainText("덮어쓰며");
  await expect(overwriteNotice).toContainText("복제");

  const putsBefore1b = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore1b + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  expect(putLog.at(-1)?.yaml).toMatch(/percent:\s*7\b/);
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- ② R11 참고 2: Delayed unedited restoreVersion(A) -> select B (delayed GET B 503) -> restore completes FIRST -> GET B 503 -> A stays restored & clean ---
  await switcher.selectOption("wts_ref2");
  await expect(nameInput).toHaveValue("WTS 복원참고2");
  eventOrder.length = 0;
  armHoldRestore();
  armHoldGetBFail("wts_strat_b");
  const restoresBefore2 = restoreCount;
  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  await expect(page.locator("dialog[open]")).toContainText("WTS-R12버전");
  await page.locator("dialog[open]").getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await expect.poll(() => restoreArrived).toBe(true);
  await page.locator("dialog[open]").getByRole("button", { name: "닫기", exact: true }).click();
  await expect(page.locator("dialog[open]")).toHaveCount(0);

  await switcher.selectOption("wts_strat_b");
  await expect.poll(() => getBFailArrived).toBe(true);

  releaseHoldRestore();
  await expect.poll(() => restoreCount).toBe(restoresBefore2 + 1);
  await expect(nameInput).toHaveValue("WTS 복원참고2 복원본");

  releaseHoldGetBFail();
  await expect.poll(() => getBFailDone).toBe(true);
  await expect(page.getByRole("alert").filter({ hasText: "WTS B 조회 일시 오류 (503)" })).toBeVisible();
  expect(eventOrder).toEqual(["RESTORE_SENT", "GET_B_503_SENT"]);
  await expect(nameInput).toHaveValue("WTS 복원참고2 복원본");
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);
  await expect(page.getByRole("status").filter({ hasText: "수정 내용은 유지되며" })).toHaveCount(0);
});

test("R13 (WTS): 참고 1 동일해시 오경고 제거·참고 2 경고 유지/확인 닫기·참고 4 늦은 GET 승격·선제 #1 템플릿 조회중 수정 보호·선제 #2 빈 이름 차단", async ({ page }) => {
  test.setTimeout(90_000);
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const makeYaml = (id: string, name: string, value: number, stopPct = 5) => `version: "1.2"
metadata:
  name: ${name}
  description: R13 WTS ${id}
  tags: []
strategy:
  id: ${id}
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: ${value}
  exit:
    logic: OR
    conditions: []
risk:
  stop_loss:
    enabled: true
    percent: ${stopPct}
watch_bot:
  signal_timeframe: 1d
`;

  const store = new Map<string, string>([
    ["wts_ref1", makeYaml("wts_ref1", "WTS R13참고1", 101, 5)],
    ["wts_ref2", makeYaml("wts_ref2", "WTS R13참고2", 102, 5)],
    ["wts_ref4", makeYaml("wts_ref4", "WTS R13참고4", 104, 5)],
    ["wts_strat_b", makeYaml("wts_strat_b", "WTS 전략 B", 200, 5)],
  ]);
  const tplSlowYaml = makeYaml("tpl_slow", "WTS 느린 템플릿", 300, 5);
  const putLog: Array<{ id: string; yaml: string; status: number }> = [];

  // Barrier 1: Hold PUT response
  let holdPutId: string | null = null;
  let holdPutCommitBefore = false;
  let putArrivedId: string | null = null;
  let releasePutResolve: (() => void) | null = null;
  let holdPutPromise: Promise<void> | null = null;
  const armHoldPut = (id: string, commitBeforeHold: boolean) => {
    holdPutId = id;
    holdPutCommitBefore = commitBeforeHold;
    putArrivedId = null;
    holdPutPromise = new Promise<void>((r) => { releasePutResolve = r; });
  };
  const releaseHoldPut = () => {
    releasePutResolve?.();
    holdPutId = null;
    releasePutResolve = null;
    holdPutPromise = null;
  };

  // Barrier 2: Hold GET (captures pre-save snapshot before waiting)
  let holdGetId: string | null = null;
  let getArrivedId: string | null = null;
  let releaseGetResolve: (() => void) | null = null;
  let holdGetPromise: Promise<void> | null = null;
  const armHoldGet = (id: string) => {
    holdGetId = id;
    getArrivedId = null;
    holdGetPromise = new Promise<void>((r) => { releaseGetResolve = r; });
  };
  const releaseHoldGet = () => {
    releaseGetResolve?.();
    holdGetId = null;
    releaseGetResolve = null;
    holdGetPromise = null;
  };

  // Barrier 3: Hold getTemplateYaml
  let holdTplId: string | null = null;
  let tplArrived = false;
  let releaseTplResolve: (() => void) | null = null;
  let holdTplPromise: Promise<void> | null = null;
  const armHoldTpl = (id: string) => {
    holdTplId = id;
    tplArrived = false;
    holdTplPromise = new Promise<void>((r) => { releaseTplResolve = r; });
  };
  const releaseHoldTpl = () => {
    releaseTplResolve?.();
    holdTplId = null;
    releaseTplResolve = null;
    holdTplPromise = null;
  };

  const waitWithTimeout = (p: Promise<void> | null, ms: number) =>
    p ? Promise.race([p, new Promise<void>((r) => setTimeout(r, ms))]) : Promise.resolve();

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({
      json: {
        success: true,
        data: [{ id: "tpl_slow", name: "WTS 느린 템플릿", category: "trend" }],
        total: 1,
        templates: [{ id: "tpl_slow", name: "WTS 느린 템플릿", category: "trend" }],
      },
    }),
  );
  await page.route("**/api/files/templates/*", async (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-1) ?? "");
    if (holdTplId === id && holdTplPromise) {
      tplArrived = true;
      await waitWithTimeout(holdTplPromise, 8000);
    }
    return route.fulfill({
      json: { success: true, data: { id, name: "WTS 느린 템플릿", yaml: tplSlowYaml } },
    });
  });
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string; expected_sha256?: string | null };
      const shouldHold = holdPutId === id && Boolean(holdPutPromise);
      if (shouldHold && holdPutCommitBefore) {
        const existing = store.get(id);
        if (existing && body.expected_sha256 && body.expected_sha256 !== sha(existing)) {
          putLog.push({ id, yaml: body.yaml_content, status: 409 });
          return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
        }
        store.set(id, body.yaml_content);
        putArrivedId = id;
        await waitWithTimeout(holdPutPromise, 8000);
        putLog.push({ id, yaml: body.yaml_content, status: 200 });
        const info = strategyInfoFromYaml(id, body.yaml_content);
        return route.fulfill({
          status: 200,
          json: {
            success: true,
            data: { id, storage_id: id, name: info.name, yaml: body.yaml_content, source_sha256: sha(body.yaml_content), readonly: false, template: false },
          },
        });
      }
      if (shouldHold) {
        putArrivedId = id;
        await waitWithTimeout(holdPutPromise, 8000);
      }
      const existing = store.get(id);
      if (existing && body.expected_sha256 && body.expected_sha256 !== sha(existing)) {
        putLog.push({ id, yaml: body.yaml_content, status: 409 });
        return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
      }
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: { id, storage_id: id, name: info.name, yaml: body.yaml_content, source_sha256: sha(body.yaml_content), readonly: false, template: false },
        },
      });
    }
    const snapYaml = store.get(id) ?? "";
    const snapInfo = strategyInfoFromYaml(id, snapYaml);
    const snapSha = sha(snapYaml);
    if (holdGetId === id && holdGetPromise) {
      getArrivedId = id;
      await waitWithTimeout(holdGetPromise, 8000);
    }
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: { id, storage_id: id, name: snapInfo.name, yaml: snapYaml, source_sha256: snapSha, readonly: false, template: false },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [], count: 0 } } }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");
  const staleWarning = page.getByTestId("strategy-stale-base-warning");

  // --- ① R12 참고 1: Same-hash late PUT response -> 0 stale-base warning, normal save notice, follow-up save 200 OK ---
  await switcher.selectOption("wts_ref1");
  await expect(nameInput).toHaveValue("WTS R13참고1");
  armHoldPut("wts_ref1", true);
  const putsBefore1 = putLog.length;
  await nameInput.fill("WTS R13참고1 새이름");
  await saveBtn.click();
  await expect.poll(() => putArrivedId).toBe("wts_ref1");

  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  await switcher.selectOption("wts_ref1");
  await expect(nameInput).toHaveValue("WTS R13참고1 새이름");
  await page.getByRole("button", { name: "손절 5%", exact: true }).click();
  await page.getByLabel("손절 폭 (%)").fill("7");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();

  releaseHoldPut();
  await expect.poll(() => putLog.length).toBe(putsBefore1 + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  await expect(page.getByRole("status").filter({ hasText: "전략을 저장했습니다." })).toBeVisible();
  await expect(staleWarning).toHaveCount(0);

  const putsBefore1b = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore1b + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  expect(putLog.at(-1)?.yaml).toContain("WTS R13참고1 새이름");
  expect(putLog.at(-1)?.yaml).toMatch(/percent:\s*7\b/);
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- ② R12 참고 2: Pre-save version late PUT response -> stale-base warning stays across further edits and closes on 확인 ---
  await switcher.selectOption("wts_ref2");
  await expect(nameInput).toHaveValue("WTS R13참고2");
  armHoldPut("wts_ref2", false);
  const putsBefore2 = putLog.length;
  await nameInput.fill("WTS R13참고2 이름변경");
  await saveBtn.click();
  await expect.poll(() => putArrivedId).toBe("wts_ref2");

  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  await switcher.selectOption("wts_ref2");
  await expect(nameInput).toHaveValue("WTS R13참고2");
  if ((await page.getByLabel("손절 폭 (%)").count()) === 0) {
    await page.getByRole("button", { name: "손절 5%", exact: true }).click();
  }
  await page.getByLabel("손절 폭 (%)").fill("7");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();

  releaseHoldPut();
  await expect.poll(() => putLog.length).toBe(putsBefore2 + 1);
  await expect(staleWarning).toBeVisible();
  await expect(staleWarning).toContainText("앞서 요청한 저장이 서버에 반영");

  await page.getByLabel("손절 폭 (%)").fill("8");
  await expect(staleWarning).toBeVisible();
  await staleWarning.getByRole("button", { name: "확인", exact: true }).click();
  await expect(staleWarning).toHaveCount(0);

  // Discard dirty edits cleanly
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  // --- ③ R12 참고 4: Delayed GET A (old snapshot) arrives AFTER PUT A finishes -> promoted to saved version & follow-up save 200 OK ---
  await switcher.selectOption("wts_ref4");
  await expect(nameInput).toHaveValue("WTS R13참고4");
  armHoldPut("wts_ref4", false);
  const putsBefore3 = putLog.length;
  await nameInput.fill("WTS R13참고4 저장본");
  await saveBtn.click();
  await expect.poll(() => putArrivedId).toBe("wts_ref4");

  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  armHoldGet("wts_ref4");
  await switcher.selectOption("wts_ref4");
  await expect.poll(() => getArrivedId).toBe("wts_ref4");

  releaseHoldPut();
  await expect.poll(() => putLog.length).toBe(putsBefore3 + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  await page.waitForTimeout(150);
  releaseHoldGet();

  await expect(nameInput).toHaveValue("WTS R13참고4 저장본");
  await nameInput.fill("WTS R13참고4 후속저장");
  const putsBefore3b = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore3b + 1);
  expect(putLog.at(-1)?.id).toBe("wts_ref4");
  expect(putLog.at(-1)?.status).toBe(200);
  expect(putLog.at(-1)?.yaml).toContain("WTS R13참고4 후속저장");
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- ④ 선제 #1: In-flight edit during delayed getTemplateYaml prompts unsaved-changes-dialog and preserves edits on 계속 편집 ---
  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  armHoldTpl("tpl_slow");
  await switcher.selectOption("tpl_slow");
  await expect.poll(() => tplArrived).toBe(true);
  await nameInput.fill("WTS 템플릿 조회중 수정");
  releaseHoldTpl();
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "계속 편집", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS 템플릿 조회중 수정");

  // --- ⑤ 선제 #2: Empty strategy name blocks save with Korean build error and recovers on re-entry ---
  await nameInput.fill("");
  const buildErr = page.getByTestId("strategy-build-error");
  await expect(buildErr).toBeVisible();
  await expect(buildErr).toContainText("전략 이름을 입력해 주세요.");
  await expect(saveBtn).toBeDisabled();

  await nameInput.fill("WTS 복원된 전략 이름");
  await expect(buildErr).toHaveCount(0);
  await expect(saveBtn).toBeEnabled();
});

test("R14 (WTS): R13-MINOR-1 원문 보존·R13-MINOR-2 다른 탭 H3 재조회·참고 1 확인창 중 저장 재조회·참고 3 503 경고 유지·참고 5 레거시 실패 안내 해제", async ({ page }) => {
  test.setTimeout(90_000);
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const makeYaml = (id: string, name: string, value: number, stopPct = 5) => `version: "1.2"
metadata:
  name: ${name}
  description: R14 WTS ${id}
  tags: []
strategy:
  id: ${id}
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: ${value}
  exit:
    logic: OR
    conditions: []
risk:
  stop_loss:
    enabled: true
    percent: ${stopPct}
watch_bot:
  signal_timeframe: 1d
`;

  const store = new Map<string, string>([
    ["wts_r14_m1", makeYaml("wts_r14_m1", "WTS R14검증", 101, 5)],
    ["wts_r14_m2", makeYaml("wts_r14_m2", "WTS R14마이너2", 102, 5)],
    ["wts_r14_ref1", makeYaml("wts_r14_ref1", "WTS R14참고1", 103, 5)],
    ["wts_r14_ref3", makeYaml("wts_r14_ref3", "WTS R14참고3", 104, 5)],
    ["wts_strat_b", makeYaml("wts_strat_b", "WTS 전략 B", 200, 5)],
  ]);

  const brokenLegacyState = parseYamlToBuilderState(makeYaml("legacy_bad", "깨진 보관함 전략", 100)).state;
  brokenLegacyState.entry.conditions[0] = {
    ...brokenLegacyState.entry.conditions[0],
    operator: "between",
    low: { type: "value", value: 150 },
    high: { type: "value", value: 100 },
  };
  const brokenLegacy: StoredStrategy = {
    id: "custom_legacy_broken",
    name: "깨진 보관함 전략",
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state: brokenLegacyState,
  };

  let validateErrorMsg: string | null = null;
  let putReject422Msg: string | null = null;
  let failPut503Id: string | null = null;
  const putLog: Array<{ id: string; yaml: string; status: number }> = [];
  const getCountById = new Map<string, number>();

  // Barrier 1: Hold PUT response
  let holdPutId: string | null = null;
  let holdPutCommitBefore = false;
  let putArrivedId: string | null = null;
  let releasePutResolve: (() => void) | null = null;
  let holdPutPromise: Promise<void> | null = null;
  const armHoldPut = (id: string, commitBeforeHold: boolean) => {
    holdPutId = id;
    holdPutCommitBefore = commitBeforeHold;
    putArrivedId = null;
    holdPutPromise = new Promise<void>((r) => { releasePutResolve = r; });
  };
  const releaseHoldPut = () => {
    releasePutResolve?.();
    holdPutId = null;
    releasePutResolve = null;
    holdPutPromise = null;
  };

  // Barrier 2: Hold GET (snapshots current store BEFORE waiting)
  let holdGetId: string | null = null;
  let getArrivedId: string | null = null;
  let releaseGetResolve: (() => void) | null = null;
  let holdGetPromise: Promise<void> | null = null;
  const armHoldGet = (id: string) => {
    holdGetId = id;
    getArrivedId = null;
    holdGetPromise = new Promise<void>((r) => { releaseGetResolve = r; });
  };
  const releaseHoldGet = () => {
    releaseGetResolve?.();
    holdGetId = null;
    releaseGetResolve = null;
    holdGetPromise = null;
  };

  const waitWithTimeout = (p: Promise<void> | null, ms: number) =>
    p ? Promise.race([p, new Promise<void>((r) => setTimeout(r, ms))]) : Promise.resolve();

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({
      json: validateErrorMsg
        ? { status: "success", report: { valid: false, errors: [validateErrorMsg], warnings: [] } }
        : { status: "success", report: { valid: true, errors: [], warnings: [] } },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string; expected_sha256?: string | null };
      if (putReject422Msg) {
        putLog.push({ id, yaml: body.yaml_content, status: 422 });
        return route.fulfill({
          status: 422,
          json: {
            success: false,
            message: "전략 내용을 확인한 뒤 다시 저장해 주세요.",
            error_code: "STRATEGY_DOCUMENT_INVALID",
            first_error: {
              code: "STRATEGY_DOCUMENT_INVALID",
              path: "strategy",
              message: putReject422Msg,
            },
          },
        });
      }
      if (failPut503Id === id) {
        putLog.push({ id, yaml: body.yaml_content, status: 503 });
        return route.fulfill({ status: 503, json: { success: false, message: "저장소 일시 오류 (503)" } });
      }
      const shouldHold = holdPutId === id && Boolean(holdPutPromise);
      if (shouldHold && holdPutCommitBefore) {
        const existing = store.get(id);
        if (existing && body.expected_sha256 && body.expected_sha256 !== sha(existing)) {
          putLog.push({ id, yaml: body.yaml_content, status: 409 });
          return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
        }
        store.set(id, body.yaml_content);
        const committedInfo = strategyInfoFromYaml(id, body.yaml_content);
        const committedSha = sha(body.yaml_content);
        putArrivedId = id;
        await waitWithTimeout(holdPutPromise, 8000);
        putLog.push({ id, yaml: body.yaml_content, status: 200 });
        return route.fulfill({
          status: 200,
          json: {
            success: true,
            data: { id, storage_id: id, name: committedInfo.name, yaml: body.yaml_content, source_sha256: committedSha, readonly: false, template: false },
          },
        });
      }
      if (shouldHold) {
        putArrivedId = id;
        await waitWithTimeout(holdPutPromise, 8000);
      }
      const existing = store.get(id);
      if (existing && body.expected_sha256 && body.expected_sha256 !== sha(existing)) {
        putLog.push({ id, yaml: body.yaml_content, status: 409 });
        return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
      }
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: { id, storage_id: id, name: info.name, yaml: body.yaml_content, source_sha256: sha(body.yaml_content), readonly: false, template: false },
        },
      });
    }
    getCountById.set(id, (getCountById.get(id) ?? 0) + 1);
    const snapYaml = store.get(id) ?? "";
    const snapInfo = strategyInfoFromYaml(id, snapYaml);
    const snapSha = sha(snapYaml);
    if (holdGetId === id && holdGetPromise) {
      getArrivedId = id;
      await waitWithTimeout(holdGetPromise, 8000);
    }
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: { id, storage_id: id, name: snapInfo.name, yaml: snapYaml, source_sha256: snapSha, readonly: false, template: false },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) =>
    route.fulfill({ json: { status: "success", data: { strategies: [brokenLegacy], count: 1 } } }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");
  const staleWarning = page.getByTestId("strategy-stale-base-warning");

  // --- ① R13-MINOR-1: validateYaml & save 422 preserve position.profit raw detail alongside Korean guidance ---
  const rawPosErr =
    "EXPRESSION_INVALID: strategy.graph.nodes[0] (expr_1).data.expression: UNKNOWN_POSITION_FIELD: position.profit";
  validateErrorMsg = rawPosErr;
  await switcher.selectOption("wts_r14_m1");
  await expect(nameInput).toHaveValue("WTS R14검증");
  await nameInput.fill("WTS R14검증 수식오류");
  const statusBadge = page.getByTestId("strategy-intent-summary").getByRole("status");
  await expect(statusBadge).toContainText("지원하지 않는 포지션 항목(position.profit)");
  await expect(statusBadge).toContainText("position.profit");

  putReject422Msg = rawPosErr;
  const putsBefore1 = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore1 + 1);
  expect(putLog.at(-1)?.status).toBe(422);
  await expect(page.getByRole("alert").filter({ hasText: "position.profit" })).toContainText(
    "지원하지 않는 포지션 항목(position.profit)",
  );
  validateErrorMsg = null;
  putReject422Msg = null;

  // Discard edits and move to B
  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  // --- ② R13-MINOR-2: Other tab saves H3 while my PUT(H2) & GET(H3) overlap -> re-fetch keeps H3 & follow-up save 200 OK ---
  await switcher.selectOption("wts_r14_m2");
  await expect(nameInput).toHaveValue("WTS R14마이너2");
  armHoldPut("wts_r14_m2", true);
  const putsBefore2 = putLog.length;
  await nameInput.fill("WTS R14마이너2 내저장H2");
  await saveBtn.click();
  await expect.poll(() => putArrivedId).toBe("wts_r14_m2");

  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  // Another tab persists H3 on server
  store.set("wts_r14_m2", makeYaml("wts_r14_m2", "WTS R14마이너2 다른탭H3", 333, 5));

  // Reopen A: GET A reads H3 and is delayed
  const getsBefore2 = getCountById.get("wts_r14_m2") ?? 0;
  armHoldGet("wts_r14_m2");
  await switcher.selectOption("wts_r14_m2");
  await expect.poll(() => getArrivedId).toBe("wts_r14_m2");

  // My PUT A (H2) response arrives first -> then delayed GET A (H3) resolves -> re-fetch returns H3
  releaseHoldPut();
  await expect.poll(() => putLog.length).toBe(putsBefore2 + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  await page.waitForTimeout(150);
  releaseHoldGet();

  await expect(nameInput).toHaveValue("WTS R14마이너2 다른탭H3");
  expect((getCountById.get("wts_r14_m2") ?? 0) - getsBefore2).toBeGreaterThanOrEqual(2);
  await nameInput.fill("WTS R14마이너2 H3후속저장");
  const putsBefore2b = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore2b + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  expect(putLog.at(-1)?.yaml).toContain("WTS R14마이너2 H3후속저장");
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- ③ 참고 1: PUT A (H2) finishes while unsaved-changes-dialog is open -> 저장하지 않고 이동 re-fetches H2 & follow-up save 200 OK ---
  await switcher.selectOption("wts_r14_ref1");
  await expect(nameInput).toHaveValue("WTS R14참고1");
  armHoldPut("wts_r14_ref1", false);
  const putsBefore3 = putLog.length;
  await nameInput.fill("WTS R14참고1 저장본H2");
  await saveBtn.click();
  await expect.poll(() => putArrivedId).toBe("wts_r14_ref1");

  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  // Reopen A (GET A reads old H1 and waits), edit B during fetch, release GET A -> unsaved-changes-dialog appears
  armHoldGet("wts_r14_ref1");
  await switcher.selectOption("wts_r14_ref1");
  await expect.poll(() => getArrivedId).toBe("wts_r14_ref1");
  await nameInput.fill("WTS B 확인창유도수정");
  releaseHoldGet();
  await expect(dirtyDlg).toBeVisible();

  // While dialog is open, PUT A (H2) completes
  releaseHoldPut();
  await expect.poll(() => putLog.length).toBe(putsBefore3 + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  await page.waitForTimeout(150);

  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS R14참고1 저장본H2");

  await nameInput.fill("WTS R14참고1 H2후속저장");
  const putsBefore3b = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore3b + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  expect(putLog.at(-1)?.yaml).toContain("WTS R14참고1 H2후속저장");
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- ④ 참고 3: strategy-stale-base-warning survives failed 503 save and clears on 200 save ---
  await switcher.selectOption("wts_r14_ref3");
  await expect(nameInput).toHaveValue("WTS R14참고3");
  armHoldPut("wts_r14_ref3", false);
  const putsBefore4 = putLog.length;
  await nameInput.fill("WTS R14참고3 선행저장");
  await saveBtn.click();
  await expect.poll(() => putArrivedId).toBe("wts_r14_ref3");

  await switcher.selectOption("wts_strat_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(nameInput).toHaveValue("WTS 전략 B");

  await switcher.selectOption("wts_r14_ref3");
  await expect(nameInput).toHaveValue("WTS R14참고3");
  await page.getByRole("button", { name: "손절 5%", exact: true }).click();
  await page.getByLabel("손절 폭 (%)").fill("7");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();

  releaseHoldPut();
  await expect.poll(() => putLog.length).toBe(putsBefore4 + 1);
  await expect(staleWarning).toBeVisible();

  failPut503Id = "wts_r14_ref3";
  const putsBefore4Fail = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore4Fail + 1);
  expect(putLog.at(-1)?.status).toBe(503);
  await expect(page.getByRole("alert").filter({ hasText: "503" })).toBeVisible();
  await expect(staleWarning).toBeVisible();

  failPut503Id = null;
  const putsBefore4Ok = putLog.length;
  await saveBtn.click();
  await expect.poll(() => putLog.length).toBe(putsBefore4Ok + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  await expect(staleWarning).toHaveCount(0);
  await expect(page.getByText("저장 필요", { exact: true })).toHaveCount(0);

  // --- ⑤ 참고 5: Broken legacy strategy open failure notice clears when selecting another saved strategy ---
  await page.getByRole("button", { name: /기존 보관함 전략/ }).click();
  await page.getByRole("button", { name: /편집기로 열기/ }).click();
  const legacyFailNotice = page.locator('section[aria-label="기존 보관함 전략"]').getByRole("status");
  await expect(legacyFailNotice).toContainText("열지 못했습니다");

  await switcher.selectOption("wts_strat_b");
  await expect(nameInput).toHaveValue("WTS 전략 B");
  await expect(legacyFailNotice).toHaveCount(0);
});

test("R15 (WTS): R14-MINOR-1 재조회 중 새 입력 보호·R14-MINOR-2 503 안내 유지·참고 3/4 깨진 보관함 클라이언트 오류/초안 해제·참고 2 restoreVersion 422 상세", async ({ page }) => {
  test.setTimeout(90_000);
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const makeYaml = (id: string, name: string, value: number, stopPct = 5) => `version: "1.2"
metadata:
  name: ${name}
  description: R15 WTS ${id}
  tags: []
strategy:
  id: ${id}
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: ${value}
  exit:
    logic: OR
    conditions: []
risk:
  stop_loss:
    enabled: true
    percent: ${stopPct}
watch_bot:
  signal_timeframe: 1d
`;

  const store = new Map<string, string>([
    ["wts_r15_a", makeYaml("wts_r15_a", "WTS R15A", 101, 5)],
    ["wts_r15_b", makeYaml("wts_r15_b", "WTS R15B", 202, 5)],
  ]);
  const templateYaml = makeYaml("tpl_r15", "WTS R15 템플릿", 303, 5);

  const brokenLegacyBase = parseYamlToBuilderState(makeYaml("legacy_r15_bad", "R15 깨진 보관함", 100)).state;
  const brokenLegacy: StoredStrategy = {
    id: "custom_legacy_r15_broken",
    name: "R15 깨진 보관함",
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state: {
      ...brokenLegacyBase,
      entry: null as unknown as StoredStrategy["state"]["entry"],
    },
  };

  let customStrategiesMode: "503" | "broken" = "503";
  const putLog: Array<{ id: string; yaml: string; status: number }> = [];

  // Barrier 1: Hold PUT A
  let holdPutId: string | null = null;
  let putArrivedId: string | null = null;
  let releasePutResolve: (() => void) | null = null;
  let holdPutPromise: Promise<void> | null = null;
  const armHoldPut = (id: string) => {
    holdPutId = id;
    putArrivedId = null;
    holdPutPromise = new Promise<void>((r) => { releasePutResolve = r; });
  };
  const releaseHoldPut = () => {
    releasePutResolve?.();
    holdPutId = null;
    releasePutResolve = null;
    holdPutPromise = null;
  };

  // Barrier 2: Hold GET A (re-armable for #1 and #2 re-fetch)
  let holdGetId: string | null = null;
  let getArrivedCount = 0;
  let releaseGetResolve: (() => void) | null = null;
  let holdGetPromise: Promise<void> | null = null;
  const armHoldGet = (id: string) => {
    holdGetId = id;
    holdGetPromise = new Promise<void>((r) => { releaseGetResolve = r; });
  };
  const releaseHoldGet = () => {
    releaseGetResolve?.();
    holdGetId = null;
    releaseGetResolve = null;
    holdGetPromise = null;
  };

  const waitWithTimeout = (p: Promise<void> | null, ms: number) =>
    p ? Promise.race([p, new Promise<void>((r) => setTimeout(r, ms))]) : Promise.resolve();

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({
      json: {
        success: true,
        total: 1,
        data: [{ id: "tpl_r15", name: "WTS R15 템플릿", description: "R15 템플릿", category: "trend", tags: [] }],
        templates: [{ id: "tpl_r15", name: "WTS R15 템플릿", description: "R15 템플릿", category: "trend", tags: [] }],
      },
    }),
  );
  await page.route("**/api/files/templates/*", (route) =>
    route.fulfill({
      json: {
        success: true,
        data: { id: "tpl_r15", name: "WTS R15 템플릿", yaml: templateYaml },
      },
    }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions/*/restore", (route) =>
    route.fulfill({
      status: 422,
      json: {
        success: false,
        message: "버전 복원에 실패했습니다.",
        error_code: "STRATEGY_DOCUMENT_INVALID",
        first_error: {
          code: "STRATEGY_DOCUMENT_INVALID",
          path: "strategy",
          message:
            "EXPRESSION_INVALID: strategy.graph.nodes[0] (expr_1).data.expression: UNKNOWN_POSITION_FIELD: position.profit",
        },
      },
    }),
  );
  await page.route("**/api/strategies/*/versions", (route) =>
    route.fulfill({
      json: {
        success: true,
        data: {
          versions: [
            { version_id: "v_r15_invalid", saved_at: "2026-12-30 09:00 (R15 422버전)", sha256: "d".repeat(64) },
          ],
        },
      },
    }),
  );
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string; expected_sha256?: string | null };
      if (holdPutId === id && holdPutPromise) {
        putArrivedId = id;
        await waitWithTimeout(holdPutPromise, 8000);
      }
      store.set(id, body.yaml_content);
      putLog.push({ id, yaml: body.yaml_content, status: 200 });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: { id, storage_id: id, name: info.name, yaml: body.yaml_content, source_sha256: sha(body.yaml_content), readonly: false, template: false },
        },
      });
    }
    const snapYaml = store.get(id) ?? "";
    const snapInfo = strategyInfoFromYaml(id, snapYaml);
    const snapSha = sha(snapYaml);
    if (holdGetId === id && holdGetPromise) {
      getArrivedCount += 1;
      await waitWithTimeout(holdGetPromise, 8000);
    }
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: { id, storage_id: id, name: snapInfo.name, yaml: snapYaml, source_sha256: snapSha, readonly: false, template: false },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies**", (route) => {
    if (customStrategiesMode === "503") {
      return route.fulfill({ status: 503, json: { status: "error", message: "보관함 저장소 일시 오류 (503)" } });
    }
    return route.fulfill({ json: { status: "success", data: { strategies: [brokenLegacy], count: 1 } } });
  });

  // --- ② R14-MINOR-2: 503 legacy fetch error persists across opening saved strategy A and template ---
  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const saveBtn = page.getByRole("button", { name: "저장", exact: true });
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");
  const legacySection = page.locator('section[aria-label="기존 보관함 전략"]');

  await expect(legacySection.getByRole("status")).toContainText("기존 보관함 전략을 불러오지 못했습니다");
  await switcher.selectOption("wts_r15_a");
  await expect(nameInput).toHaveValue("WTS R15A");
  await expect(legacySection.getByRole("status")).toContainText("기존 보관함 전략을 불러오지 못했습니다");

  await switcher.selectOption("tpl_r15");
  await expect(nameInput).toHaveValue("WTS R15 템플릿");
  await expect(legacySection.getByRole("status")).toContainText("기존 보관함 전략을 불러오지 못했습니다");

  // --- ① R14-MINOR-1: New edit during re-fetch after unsaved-changes-dialog re-prompts and preserves edit on 계속 편집 ---
  await switcher.selectOption("wts_r15_a");
  await expect(nameInput).toHaveValue("WTS R15A");

  armHoldPut("wts_r15_a");
  const putsBefore1 = putLog.length;
  await nameInput.fill("WTS R15A 저장본H2");
  await saveBtn.click();
  await expect.poll(() => putArrivedId).toBe("wts_r15_a");

  await switcher.selectOption("wts_r15_b");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS R15B");

  getArrivedCount = 0;
  armHoldGet("wts_r15_a");
  await switcher.selectOption("wts_r15_a");
  await expect.poll(() => getArrivedCount).toBe(1);
  await nameInput.fill("WTS R15B 1차수정");
  releaseHoldGet();
  await expect(dirtyDlg).toBeVisible();

  releaseHoldPut();
  await expect.poll(() => putLog.length).toBe(putsBefore1 + 1);
  expect(putLog.at(-1)?.status).toBe(200);
  await page.waitForTimeout(150);

  armHoldGet("wts_r15_a");
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect.poll(() => getArrivedCount).toBe(2);

  await nameInput.fill("WTS R15B 재조회중 새입력");
  releaseHoldGet();

  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "계속 편집", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS R15B 재조회중 새입력");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();

  // --- ④ 참고 2: restoreVersion 422 surfaces Korean guidance + position.profit raw detail ---
  await switcher.selectOption("wts_r15_a");
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장하지 않고 이동", exact: true }).click();
  await expect(dirtyDlg).toBeHidden();
  await expect(nameInput).toHaveValue("WTS R15A 저장본H2");

  await page.getByRole("button", { name: /YAML · 이력/ }).click();
  const yamlDlg = page.locator("dialog[open]");
  await expect(yamlDlg).toContainText("R15 422버전");
  await yamlDlg.getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await yamlDlg.getByRole("button", { name: "닫기", exact: true }).click();
  const restoreAlert = page.getByRole("alert").filter({ hasText: "position.profit" });
  await expect(restoreAlert).toBeVisible();
  await expect(restoreAlert).toContainText("지원하지 않는 포지션 항목(position.profit)");

  // --- ③ 참고 3 & 4: Broken legacy client serialization error omits "서버 검증에서 거절되었습니다" and clears on quick-start draft ---
  customStrategiesMode = "broken";
  await page.reload({ waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();

  await page.getByRole("button", { name: /기존 보관함 전략/ }).click();
  await page.getByRole("button", { name: /편집기로 열기/ }).click();
  const openErrStatus = legacySection.getByRole("status");
  await expect(openErrStatus).toBeVisible();
  await expect(openErrStatus).toContainText("기존 보관함 전략을 열지 못했습니다");
  await expect(openErrStatus).not.toContainText("서버 검증에서 거절되었습니다");

  await page.getByRole("button", { name: /새 전략 \/ 템플릿/ }).click();
  await page.locator("dialog[open]").getByRole("button", { name: /처음부터 직접 만들기/ }).click();
  await expect(openErrStatus).toHaveCount(0);
});

test("R16 (WTS): 참고 1 보관함 삭제 시 열기 실패 안내 해제·참고 2 손상된 보관함 한국어화·참고 3 이력 창 내부 복원 422/503 오류 표시 및 닫기/재오픈 동작", async ({ page }) => {
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const stratYaml = `version: "1.2"
metadata:
  name: WTS R16 전략
  description: R16 WTS 테스트
  tags: []
strategy:
  id: wts_r16_a
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: 100
  exit:
    logic: OR
    conditions: []
watch_bot:
  signal_timeframe: 1d
`;
  const brokenLegacyBase = parseYamlToBuilderState(stratYaml.replace("wts_r16_a", "legacy_r16_bad").replace("WTS R16 전략", "R16 손상 보관함")).state;
  const brokenLegacy: StoredStrategy = {
    id: "custom_legacy_r16_broken",
    name: "R16 손상 보관함",
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state: {
      ...brokenLegacyBase,
      entry: null as unknown as StoredStrategy["state"]["entry"],
    },
  };
  let legacyStore: StoredStrategy[] = [brokenLegacy];
  let restoreMode: "422" | "503" = "422";

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [strategyInfoFromYaml("wts_r16_a", stratYaml)],
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions/*/restore", (route) => {
    if (restoreMode === "422") {
      return route.fulfill({
        status: 422,
        json: {
          success: false,
          message: "버전 복원에 실패했습니다.",
          error_code: "STRATEGY_DOCUMENT_INVALID",
          first_error: {
            code: "STRATEGY_DOCUMENT_INVALID",
            path: "strategy",
            message:
              "EXPRESSION_INVALID: strategy.graph.nodes[0] (expr_1).data.expression: UNKNOWN_POSITION_FIELD: position.profit",
          },
        },
      });
    }
    return route.fulfill({
      status: 503,
      json: {
        success: false,
        message: "복원 저장소 일시 오류 (503)",
      },
    });
  });
  await page.route("**/api/strategies/*/versions", (route) =>
    route.fulfill({
      json: {
        success: true,
        data: {
          versions: [
            { version_id: "v_wts_r16_1", saved_at: "2026-12-30 10:00 (WTS R16 버전)", sha256: "f".repeat(64) },
          ],
        },
      },
    }),
  );
  await page.route("**/api/strategies/*/yaml", (route) => {
    const info = strategyInfoFromYaml("wts_r16_a", stratYaml);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id: "wts_r16_a",
          storage_id: "wts_r16_a",
          name: info.name,
          yaml: stratYaml,
          source_sha256: sha(stratYaml),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies/import", (route) => {
    const payload = route.request().postDataJSON() as { delete_id?: string };
    if (payload.delete_id) {
      legacyStore = legacyStore.filter((item) => item.id !== payload.delete_id);
    }
    return route.fulfill({
      status: 200,
      json: {
        status: "success",
        data: {
          user: "w6",
          mode: "prod",
          count: legacyStore.length,
          strategies: legacyStore,
        },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies", (route) =>
    route.fulfill({
      status: 200,
      json: {
        status: "success",
        data: {
          user: "w6",
          mode: "prod",
          count: legacyStore.length,
          strategies: legacyStore,
        },
      },
    }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();

  const legacySection = page.locator('section[aria-label="기존 보관함 전략"]');

  // ② 참고 2: Broken legacy (entry: null) -> Korean guidance without raw JS TypeError or server-validation wording
  await legacySection.getByRole("button", { name: /기존 보관함 전략/ }).click();
  await legacySection.getByRole("button", { name: /편집기로 열기/ }).click();
  const openErrStatus = legacySection.getByRole("status").filter({ hasText: "기존 보관함 전략을 열지 못했습니다" });
  await expect(openErrStatus).toBeVisible();
  await expect(openErrStatus).toContainText("손상된 전략 데이터 형식입니다");
  await expect(openErrStatus).not.toContainText("Cannot read properties");
  await expect(openErrStatus).not.toContainText("서버 검증에서 거절되었습니다");

  // ① 참고 1: Delete broken legacy strategy (accept window.confirm) -> deletion notice shown & open error cleared
  page.once("dialog", (dialog) => void dialog.accept());
  await legacySection
    .getByTestId("imported-strategy-custom_legacy_r16_broken")
    .getByRole("button", { name: "삭제", exact: true })
    .click();
  await expect(legacySection.getByRole("status").filter({ hasText: "'R16 손상 보관함' 전략을 삭제했습니다." })).toBeVisible();
  await expect(legacySection.getByRole("status").filter({ hasText: "기존 보관함 전략을 열지 못했습니다" })).toHaveCount(0);

  // ③ 참고 3: restoreVersion 422 & 503 shown inside open [YAML · 이력] dialog, retained in main banner after close, cleared on reopen
  await page.getByTestId("strategy-quick-switcher").selectOption("wts_r16_a");
  await expect(page.getByLabel("전략 이름")).toHaveValue("WTS R16 전략");

  const openYamlBtn = page.getByRole("button", { name: /YAML · 이력/ });
  const yamlDlg = page.locator("dialog[open]");
  await openYamlBtn.click();
  await expect(yamlDlg).toBeVisible();
  await expect(yamlDlg).toContainText("WTS R16 버전");

  // 422 failure inside dialog
  restoreMode = "422";
  await yamlDlg.getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await expect(yamlDlg).toBeVisible();
  const dlgErr = yamlDlg.getByTestId("yaml-dialog-error");
  await expect(dlgErr).toBeVisible();
  await expect(dlgErr).toContainText("지원하지 않는 포지션 항목(position.profit)");
  await expect(dlgErr).toContainText("position.profit");

  // 503 failure updates yaml-dialog-error inside dialog
  restoreMode = "503";
  await yamlDlg.getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await expect(yamlDlg).toBeVisible();
  await expect(dlgErr).toContainText("복원 저장소 일시 오류 (503)");
  await expect(dlgErr).not.toContainText("position.profit");

  // Close dialog -> main banner keeps error; reopen -> yaml-dialog-error cleared
  await yamlDlg.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(page.locator("dialog[open]")).toHaveCount(0);
  await expect(page.getByRole("alert").filter({ hasText: "복원 저장소 일시 오류 (503)" })).toBeVisible();

  await openYamlBtn.click();
  await expect(yamlDlg).toBeVisible();
  await expect(yamlDlg.getByTestId("yaml-dialog-error")).toHaveCount(0);
  await yamlDlg.getByRole("button", { name: "닫기", exact: true }).click();
});

test("R17 (WTS): R16-MINOR-1 저장 후 이동 CAS 첫 시도 200 복원·참고 1/4 이력 창 오류 보존/병기·참고 2 손상 보관함 크래시 방지·참고 5 대상별 오류 해제", async ({ page }) => {
  test.setTimeout(90_000);
  const sha = (s: string) => createHash("sha256").update(s).digest("hex");
  const makeYaml = (id: string, name: string, value: number) => `version: "1.2"
metadata:
  name: ${name}
  description: R17 WTS ${id}
  tags: []
strategy:
  id: ${id}
  category: trend
  builder_mode: stage_builder
  indicators:
    - id: sma
      alias: sma_fast
      params: { period: 5, source: close }
      output: value
  entry:
    logic: AND
    conditions:
      - indicator: sma_fast
        operator: greater_than
        value: ${value}
  exit:
    logic: OR
    conditions: []
watch_bot:
  signal_timeframe: 1d
`;
  const stratAInitial = makeYaml("wts_r17_a", "WTS R17A", 100);
  const stratARestored = makeYaml("wts_r17_a", "WTS R17A 복원본", 777);
  const stratBInitial = makeYaml("wts_r17_b", "WTS R17B", 200);
  const store = new Map<string, string>([
    ["wts_r17_a", stratAInitial],
    ["wts_r17_b", stratBInitial],
  ]);

  const validLegacyState = parseYamlToBuilderState(makeYaml("legacy_r17_ok", "R17 정상 보관함", 150)).state;
  const legacyNormal: StoredStrategy = {
    id: "custom_legacy_r17_ok",
    name: "R17 정상 보관함",
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state: validLegacyState,
  };
  const legacyEmpty: StoredStrategy = {
    id: "custom_legacy_r17_empty",
    name: "R17 빈객체 손상",
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state: {} as unknown as StoredStrategy["state"],
  };
  const legacyNullMeta: StoredStrategy = {
    id: "custom_legacy_r17_null_meta",
    name: "R17 메타누락 손상",
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state: {
      ...validLegacyState,
      metadata: null as unknown as StoredStrategy["state"]["metadata"],
    },
  };
  const legacyNullAlgo: StoredStrategy = {
    id: "custom_legacy_r17_null_algo",
    name: "R17 알고누락 손상",
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state: {
      ...validLegacyState,
      algorithm: null as unknown as StoredStrategy["state"]["algorithm"],
    },
  };
  const legacyNullGraph: StoredStrategy = {
    id: "custom_legacy_r17_null_graph",
    name: "R17 그래프누락 손상",
    createdAt: "2026-12-20T00:00:00Z",
    updatedAt: "2026-12-20T00:00:00Z",
    state: {
      ...validLegacyState,
      algorithm: { graph: null } as unknown as StoredStrategy["state"]["algorithm"],
    },
  };
  let legacyStore: StoredStrategy[] = [
    legacyEmpty,
    legacyNullMeta,
    legacyNullAlgo,
    legacyNullGraph,
    legacyNormal,
  ];

  const putLog: Array<{ id: string; status: number; expectedSha?: string | null; savedSha?: string }> = [];
  const restoreLog: Array<{ id: string; status: number; expectedSha?: string | null }> = [];
  const pageErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));

  // Barrier for holding restoreVersion on A (참고 1)
  let holdRestoreId: string | null = null;
  let restoreArrivedId: string | null = null;
  let releaseRestoreResolve: (() => void) | null = null;
  let holdRestorePromise: Promise<void> | null = null;
  const armHoldRestore = (id: string) => {
    holdRestoreId = id;
    restoreArrivedId = null;
    holdRestorePromise = new Promise<void>((r) => { releaseRestoreResolve = r; });
  };
  const releaseHoldRestore = () => {
    releaseRestoreResolve?.();
    holdRestoreId = null;
    releaseRestoreResolve = null;
    holdRestorePromise = null;
  };

  // Barrier for holding listVersions 503 (참고 4)
  let holdVersions503 = false;
  let versionsArrivedCount = 0;
  let releaseVersionsResolve: (() => void) | null = null;
  let holdVersionsPromise: Promise<void> | null = null;
  const armHoldVersions503 = () => {
    holdVersions503 = true;
    versionsArrivedCount = 0;
    holdVersionsPromise = new Promise<void>((r) => { releaseVersionsResolve = r; });
  };
  const releaseHoldVersions503 = () => {
    releaseVersionsResolve?.();
    holdVersions503 = false;
    releaseVersionsResolve = null;
    holdVersionsPromise = null;
  };

  const waitWithTimeout = (p: Promise<void> | null, ms: number) =>
    p ? Promise.race([p, new Promise<void>((r) => setTimeout(r, ms))]) : Promise.resolve();

  await page.route("**/api/strategies", (route) =>
    route.fulfill({
      json: {
        strategies: [...store.entries()].map(([id, yamlText]) => strategyInfoFromYaml(id, yamlText)),
      },
    }),
  );
  await page.route("**/api/files/templates", (route) =>
    route.fulfill({ json: { success: true, data: [], total: 0, templates: [] } }),
  );
  await page.route("**/api/strategies/validate", (route) =>
    route.fulfill({ json: { status: "success", report: { valid: true, errors: [], warnings: [] } } }),
  );
  await page.route("**/api/strategies/*/versions/*/restore", async (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/")[3] ?? "");
    const body = (route.request().postDataJSON() ?? {}) as { expected_sha256?: string | null };
    if (holdRestoreId === id && holdRestorePromise) {
      restoreArrivedId = id;
      await waitWithTimeout(holdRestorePromise, 8000);
    }
    const current = store.get(id);
    if (current && (!body.expected_sha256 || body.expected_sha256 !== sha(current))) {
      restoreLog.push({ id, status: 409, expectedSha: body.expected_sha256 ?? null });
      return route.fulfill({
        status: 409,
        json: { success: false, message: "다른 곳에서 바뀐 전략입니다. 다시 불러온 뒤 복원해 주세요." },
      });
    }
    const restoredYaml = id === "wts_r17_a" ? stratARestored : makeYaml(id, `${id} 복원본`, 888);
    store.set(id, restoredYaml);
    restoreLog.push({ id, status: 200, expectedSha: body.expected_sha256 ?? null });
    const info = strategyInfoFromYaml(id, restoredYaml);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: {
          id,
          storage_id: id,
          name: info.name,
          yaml: restoredYaml,
          source_sha256: sha(restoredYaml),
          readonly: false,
          template: false,
        },
      },
    });
  });
  await page.route("**/api/strategies/*/versions", async (route) => {
    if (holdVersions503 && holdVersionsPromise) {
      versionsArrivedCount += 1;
      await waitWithTimeout(holdVersionsPromise, 8000);
      return route.fulfill({ status: 503, json: { success: false, message: "버전 이력 조회 일시 오류 (503)" } });
    }
    return route.fulfill({
      json: {
        success: true,
        data: {
          versions: [
            { version_id: "v_wts_r17_1", saved_at: "2026-12-30 11:00 (WTS R17 버전)", sha256: "b".repeat(64) },
          ],
        },
      },
    });
  });
  await page.route("**/api/strategies/*/yaml", async (route) => {
    const method = route.request().method();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (method === "PUT") {
      const body = route.request().postDataJSON() as { yaml_content: string; expected_sha256?: string | null };
      const current = store.get(id);
      if (current && body.expected_sha256 && body.expected_sha256 !== sha(current)) {
        putLog.push({ id, status: 409, expectedSha: body.expected_sha256 });
        return route.fulfill({ status: 409, json: { success: false, message: "CAS 충돌 (409)" } });
      }
      store.set(id, body.yaml_content);
      const savedSha = sha(body.yaml_content);
      putLog.push({ id, status: 200, expectedSha: body.expected_sha256 ?? null, savedSha });
      const info = strategyInfoFromYaml(id, body.yaml_content);
      return route.fulfill({
        status: 200,
        json: {
          success: true,
          data: { id, storage_id: id, name: info.name, yaml: body.yaml_content, source_sha256: savedSha, readonly: false, template: false },
        },
      });
    }
    const yamlText = store.get(id) ?? "";
    const info = strategyInfoFromYaml(id, yamlText);
    return route.fulfill({
      status: 200,
      json: {
        success: true,
        data: { id, storage_id: id, name: info.name, yaml: yamlText, source_sha256: sha(yamlText), readonly: false, template: false },
      },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies/import", (route) => {
    const payload = route.request().postDataJSON() as { delete_id?: string };
    if (payload.delete_id) {
      legacyStore = legacyStore.filter((item) => item.id !== payload.delete_id);
    }
    return route.fulfill({
      status: 200,
      json: { status: "success", data: { user: "w6", mode: "prod", count: legacyStore.length, strategies: legacyStore } },
    });
  });
  await page.route("**/api/workspace/strategy-builder/custom-strategies", (route) =>
    route.fulfill({
      status: 200,
      json: { status: "success", data: { user: "w6", mode: "prod", count: legacyStore.length, strategies: legacyStore } },
    }),
  );

  await page.goto("/trading/builder", { waitUntil: "networkidle" });
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();

  const switcher = page.getByTestId("strategy-quick-switcher");
  const nameInput = page.getByLabel("전략 이름");
  const openYamlBtn = page.getByRole("button", { name: /YAML · 이력/ });
  const yamlDlg = page.locator("dialog[open]");
  const dirtyDlg = page.getByTestId("unsaved-changes-dialog");
  const legacySection = page.locator('section[aria-label="기존 보관함 전략"]');

  // --- ① R16-MINOR-1: Strict CAS — edit saved strategy -> 이 버전 복원 -> 저장 후 이동 -> PUT 200 + restore 200 on first try (0 409s) ---
  await switcher.selectOption("wts_r17_a");
  await expect(nameInput).toHaveValue("WTS R17A");
  await nameInput.fill("WTS R17A 저장후복원 수정");
  await expect(page.getByText("저장 필요", { exact: true })).toBeVisible();

  await openYamlBtn.click();
  await expect(yamlDlg).toBeVisible();
  await expect(yamlDlg).toContainText("WTS R17 버전");
  await yamlDlg.getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await expect(dirtyDlg).toBeVisible();
  await dirtyDlg.getByRole("button", { name: "저장 후 이동", exact: true }).click();

  await expect.poll(() => putLog.length).toBe(1);
  await expect.poll(() => restoreLog.length).toBe(1);
  expect(putLog[0].status).toBe(200);
  expect(restoreLog[0].status).toBe(200);
  expect(restoreLog[0].expectedSha).toBe(putLog[0].savedSha);
  expect(restoreLog.filter((r) => r.status === 409)).toHaveLength(0);
  await expect(nameInput).toHaveValue("WTS R17A 복원본");
  await expect(page.getByTestId("entry-formula-preview")).toContainText("777");
  await expect(page.locator("dialog[open]")).toHaveCount(0);

  // --- ② 참고 1: Hold A restore -> close -> switch to B -> trigger B yaml-dialog-error -> release A restore 200 -> B's yaml-dialog-error preserved ---
  armHoldRestore("wts_r17_a");
  const restoresBefore2 = restoreLog.length;
  await openYamlBtn.click();
  await expect(yamlDlg).toBeVisible();
  await yamlDlg.getByRole("button", { name: "이 버전 복원", exact: true }).click();
  await expect.poll(() => restoreArrivedId).toBe("wts_r17_a");
  await yamlDlg.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(page.locator("dialog[open]")).toHaveCount(0);

  await switcher.selectOption("wts_r17_b");
  await expect(nameInput).toHaveValue("WTS R17B");
  await openYamlBtn.click();
  await expect(yamlDlg).toBeVisible();
  await yamlDlg.getByLabel("전략 YAML").fill('version: "1.2"\nstrategy:\n  id: [broken');
  await yamlDlg.getByRole("button", { name: "흐름도에 반영", exact: true }).click();
  await expect(yamlDlg.getByTestId("yaml-dialog-error")).toBeVisible();
  await expect(yamlDlg.getByTestId("yaml-dialog-error")).toContainText("YAML 문법 오류");

  releaseHoldRestore();
  await expect.poll(() => restoreLog.length).toBe(restoresBefore2 + 1);
  expect(restoreLog.at(-1)?.status).toBe(200);
  await page.waitForTimeout(150);
  await expect(yamlDlg.getByTestId("yaml-dialog-error")).toBeVisible();
  await expect(yamlDlg.getByTestId("yaml-dialog-error")).toContainText("YAML 문법 오류");
  await yamlDlg.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(page.locator("dialog[open]")).toHaveCount(0);

  // --- ③ 참고 4: Delayed listVersions 503 appends to existing YAML apply error without overwriting ---
  armHoldVersions503();
  await openYamlBtn.click();
  await expect(yamlDlg).toBeVisible();
  await expect.poll(() => versionsArrivedCount).toBe(1);
  await yamlDlg.getByLabel("전략 YAML").fill('version: "1.2"\nstrategy:\n  id: [broken');
  await yamlDlg.getByRole("button", { name: "흐름도에 반영", exact: true }).click();
  await expect(yamlDlg.getByTestId("yaml-dialog-error")).toContainText("YAML 문법 오류");

  releaseHoldVersions503();
  await expect(yamlDlg.getByTestId("yaml-dialog-error")).toContainText("버전 이력 조회 일시 오류 (503)");
  await expect(yamlDlg.getByTestId("yaml-dialog-error")).toContainText("YAML 문법 오류");
  await yamlDlg.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(page.locator("dialog[open]")).toHaveCount(0);

  // --- ④ 참고 2: Corrupted legacy items ({}, metadata: null, algorithm: null, algorithm: { graph: null }) expand with 0 crashes ---
  await legacySection.getByRole("button", { name: /기존 보관함 전략/ }).click();
  await expect(page.getByTestId("strategy-flow-editor")).toBeVisible();
  expect(pageErrors).toHaveLength(0);

  for (const brokenId of [
    "custom_legacy_r17_empty",
    "custom_legacy_r17_null_meta",
    "custom_legacy_r17_null_algo",
    "custom_legacy_r17_null_graph",
  ]) {
    const card = legacySection.getByTestId(`imported-strategy-${brokenId}`);
    await expect(card).toBeVisible();
    await expect(card).toContainText("검증 필요");
  }
  await expect(legacySection.getByTestId("imported-strategy-custom_legacy_r17_ok")).toContainText("검증됨");

  // Click YAML 미리보기 on corrupted {} item -> Korean guidance, no crash, no raw TypeError
  await legacySection
    .getByTestId("imported-strategy-custom_legacy_r17_empty")
    .getByRole("button", { name: "YAML 미리보기", exact: true })
    .click();
  const previewErrStatus = legacySection.getByRole("status").filter({ hasText: "기존 보관함 전략을 열지 못했습니다" });
  await expect(previewErrStatus).toBeVisible();
  await expect(previewErrStatus).toContainText("R17 빈객체 손상");
  await expect(previewErrStatus).toContainText("손상된 전략 데이터 형식입니다");
  await expect(previewErrStatus).not.toContainText("TypeError");
  await expect(previewErrStatus).not.toContainText("Cannot read properties");
  expect(pageErrors).toHaveLength(0);

  // Click 편집기로 열기 on corrupted algorithm: { graph: null } item -> Korean guidance, no raw TypeError
  await legacySection
    .getByTestId("imported-strategy-custom_legacy_r17_null_graph")
    .locator("..")
    .getByRole("button", { name: /편집기로 열기/ })
    .click();
  const openErrStatus = legacySection.getByRole("status").filter({ hasText: "기존 보관함 전략을 열지 못했습니다" });
  await expect(openErrStatus).toBeVisible();
  await expect(openErrStatus).toContainText("R17 그래프누락 손상");
  await expect(openErrStatus).toContainText("손상된 전략 데이터 형식입니다");
  await expect(openErrStatus).not.toContainText("TypeError");
  await expect(openErrStatus).not.toContainText("Cannot read properties");
  await expect(openErrStatus).not.toContainText("서버 검증에서 거절되었습니다");
  expect(pageErrors).toHaveLength(0);

  // --- ⑤ 참고 5: Delete another normal legacy strategy -> broken strategy's open failure notice stays; then delete the broken strategy -> notice clears ---
  page.once("dialog", (dialog) => void dialog.accept());
  await legacySection
    .getByTestId("imported-strategy-custom_legacy_r17_ok")
    .getByRole("button", { name: "삭제", exact: true })
    .click();
  await expect(legacySection.getByRole("status").filter({ hasText: "'R17 정상 보관함' 전략을 삭제했습니다." })).toBeVisible();
  await expect(openErrStatus).toBeVisible();
  await expect(openErrStatus).toContainText("R17 그래프누락 손상");

  page.once("dialog", (dialog) => void dialog.accept());
  await legacySection
    .getByTestId("imported-strategy-custom_legacy_r17_null_graph")
    .getByRole("button", { name: "삭제", exact: true })
    .click();
  await expect(legacySection.getByRole("status").filter({ hasText: "'R17 그래프누락 손상' 전략을 삭제했습니다." })).toBeVisible();
  await expect(legacySection.getByRole("status").filter({ hasText: "기존 보관함 전략을 열지 못했습니다" })).toHaveCount(0);
  expect(pageErrors).toHaveLength(0);
});
