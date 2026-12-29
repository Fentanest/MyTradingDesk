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

  // Invalid YAML validation error must be surfaced after editing strategy name (never show 검증 통과)
  validateValid = false;
  await page.getByLabel("전략 이름").fill("검증 오류 확인");
  const statusBadge = page.getByTestId("strategy-intent-summary").getByRole("status");
  await expect(statusBadge).toContainText("INVALID_WATCH_BOT_RULE");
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
  expect(box!.x).toBeGreaterThan(100);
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

  // 2a) A saving (800ms) -> switch B -> 「계속 편집」 keeps [저장] disabled (처리 중…)
  putDelayById.set("wts_strat_a", 800);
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
