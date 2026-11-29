import { test, expect } from "../support/n13-offline";
import { gateway } from "../support/require-target";

test("credential status explains the Kiwoom exclusion and disables its manual validation", async ({ page }) => {
  await page.route("**/api/system/status", route => route.fulfill({
    json: {
      schema_version: 1,
      status: "healthy",
      services: [],
      readiness: { status: "ready", dependencies: [] },
      credentials: ["kiwoom:prod", "kis:prod"].map(id => ({
        id, owner: "api-gateway", credential_kind: "app_key", configured: true,
        masked_value: "••••", last_operation_class: "", last_result_class: "",
      })),
    },
  }));
  await page.route("**/api/markets/realtime/keys", route => route.fulfill({
    json: { keys: [], overflow: [], assignments: {}, demand: {}, apply: "" },
  }));
  await page.goto(gateway + "/trading/system/status");
  await page.getByText("관리자 도구 · 수집 및 인증 상세", { exact: true }).click();
  const kiwoom = page.getByRole("row").filter({ hasText: "kiwoom:prod" });
  const excluded = kiwoom.getByRole("button", { name: "실계좌 안전 경계 — 수동 검증 제외" });
  await expect(excluded).toBeVisible();
  await expect(excluded).toBeDisabled();
  await expect(excluded).toHaveAttribute("title", "키움 실계좌에는 자동·수동 연결 확인을 실행하지 않습니다.");
  await expect(page.getByRole("row").filter({ hasText: "kis:prod" }).getByRole("button", { name: "지금 검증" })).toBeEnabled();
});
