import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
import { ApiError } from "@/lib/api/client";
import { stableAccountLabels } from "@/components/portfolio/native-display";
import { percentToRatio, ratioToPercent } from "./pricing-display";
import type { PricingChargeFields, PricingSettingsRow } from "@/lib/api/pricing";

// SW-P6 D08·D37: execute the actual Panel load/select/write code with
// controllable responses. Late answers for an earlier account must not move the
// selection or rows; a failed first load must be retryable.
const source = ts.createSourceFile("PricingSettingsPanel.tsx", readFileSync(new URL("./PricingSettingsPanel.tsx", import.meta.url), "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
function declaration(name: string): string {
  let found = "";
  const visit = (node: ts.Node) => {
    if (found) return;
    if (ts.isVariableDeclaration(node) && node.name.getText(source) === name) found = `const ${node.getText(source)};`;
    else if (ts.isFunctionDeclaration(node) && node.name?.text === name) found = node.getText(source).replace(/^export\s+/, "");
    else ts.forEachChild(node, visit);
  };
  visit(source);
  assert.ok(found, name);
  return found;
}
const code = ["writeFailureText", "loadFailureText", "load", "scopedMessage", "selectAccount", "challengeFor", "write", "saveRow"].map(declaration).join("\n")
  + "\nreturn { load, selectAccount, saveRow, selectedRef, scopedMessage };";
const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;

type Deferred<T> = { promise: Promise<T>; resolve: (value: T) => void; reject: (cause: unknown) => void };
function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void; let reject!: (cause: unknown) => void;
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}
const settingsFor = (account: string) => ({ selected_account_ref: account || undefined, accounts: [{ broker: "kis", broker_label: "한국투자증권", account_ref: "acct_A" }, { broker: "kiwoom", broker_label: "키움증권", account_ref: "acct_B" }], rows: [{ row_id: `row-${account}` }] });

function panel(selectedAccount = "", overrides: { issueOperatorChallenge?: () => Promise<{ challenge_id: string }> } = {}) {
  const state = { settings: null as null | { selected_account_ref?: string }, selectedAccount, loading: false, busy: false, loadError: "", error: null as unknown, notice: null as null | { account: string; text: string }, unconfirmed: {} as Record<string, unknown>, writeUnconfirmed: {} as Record<string, unknown> };
  const requests: Array<{ account: string; reply: Deferred<unknown> }> = [];
  const patches: Array<{ account: string; patch?: Record<string, string>; reply: Deferred<unknown> }> = [];
  const deps = {
    useCallback: (fn: unknown) => fn, ApiError,
    selectedRef: { current: selectedAccount }, loadSeq: { current: 0 }, clock: { current: 0 }, savedAt: { current: {} },
    labelsRef: { current: stableAccountLabels(settingsFor("").accounts) }, stableAccountLabels,
    setUnconfirmed: (value: unknown) => { state.unconfirmed = typeof value === "function" ? value(state.unconfirmed) : value; },
    setWriteUnconfirmed: (value: unknown) => { state.writeUnconfirmed = typeof value === "function" ? value(state.writeUnconfirmed) : value; },
    getPricingSettings: (account: string) => { const reply = deferred<unknown>(); requests.push({ account, reply }); return reply.promise; },
    setSettings: (value: typeof state.settings) => { state.settings = value; },
    setSelectedAccount: (value: string) => { state.selectedAccount = value; },
    setDrafts: () => undefined,
    setLoading: (value: boolean) => { state.loading = value; },
    setLoadError: (value: string) => { state.loadError = value; },
    setBusy: (value: boolean) => { state.busy = value; },
    setError: (value: unknown) => { state.error = value; },
    setNotice: (value: typeof state.notice) => { state.notice = value; },
    crypto: { randomUUID: () => "uuid" }, webSessionGeneration: () => 0, assertWebSessionGeneration: () => undefined,
    issueOperatorChallenge: overrides.issueOperatorChallenge ?? (async () => ({ challenge_id: "challenge" })),
    patchPricingRow: (account: string, _row: string, patch: Record<string, string>) => { const reply = deferred<unknown>(); patches.push({ account, patch, reply }); return reply.promise; },
    percentToRatio,
    publishPricingRevision: () => undefined,
    editablePath: () => "/notional_rate", drafts: { "row-acct_A": "0.001", "row-2": "0.002", "row-pct": "0.0036396", "row-bad": "100" } as Record<string, string>, selectedAccount,
  };
  const api = new Function(...Object.keys(deps), js)(...Object.values(deps)) as {
    load: (account: string) => Promise<void>; selectAccount: (account: string) => void;
    saveRow: (row: { row_id: string }) => Promise<void>; selectedRef: { current: string };
    scopedMessage: (message: { account: string; text: string }) => string;
  };
  return { state, requests, patches, api };
}
const tick = () => new Promise<void>(resolve => setImmediate(resolve));

test("SW-P6 D08 late discovery and late account A answers do not revert a later pick of B", async () => {
  const { state, requests, api } = panel();
  void api.load(""); // initial discovery
  api.selectAccount("acct_A");
  api.selectAccount("acct_B");
  requests[2].reply.resolve(settingsFor("acct_B"));
  await tick();
  requests[1].reply.resolve(settingsFor("acct_A"));
  requests[0].reply.resolve(settingsFor("acct_A")); // a single-account style discovery answer arriving last
  await tick();
  assert.equal(state.selectedAccount, "acct_B");
  assert.equal(state.settings?.selected_account_ref, "acct_B");
  assert.equal(state.loading, false);
});

test("SW-P6 D08 control: discovery alone adopts the server's single-account pick", async () => {
  const { state, requests, api } = panel();
  void api.load("");
  requests[0].reply.resolve(settingsFor("acct_A"));
  await tick();
  assert.equal(state.selectedAccount, "acct_A");
  assert.equal(api.selectedRef.current, "acct_A");
});

test("SW-P6 D08 a save on A that finishes after switching to B neither reloads A nor moves the screen", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  const saving = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  api.selectAccount("acct_B");
  requests[0].reply.resolve(settingsFor("acct_B"));
  await tick();
  assert.equal(patches[0].account, "acct_A"); // the write stays bound to the account it started on
  patches[0].reply.resolve({ pricing_revision: "r2" });
  await saving;
  assert.deepEqual(requests.map(request => request.account), ["acct_B"]);
  assert.equal(state.selectedAccount, "acct_B");
  assert.equal(state.settings?.selected_account_ref, "acct_B");
  assert.deepEqual(state.notice, { account: "acct_A", text: "저장했습니다. 보유종목 비용 평가에 반영됩니다." });
  const shownOnB = panel("acct_B").api.scopedMessage(state.notice!);
  assert.equal(shownOnB, "한국투자증권 · 계좌 1 · 저장했습니다. 보유종목 비용 평가에 반영됩니다.");
  assert.doesNotMatch(shownOnB, /acct_/);
});

test("SW-P6 D08 control: a save without switching reloads the same account", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  const saving = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  patches[0].reply.resolve({ pricing_revision: "r2" });
  await tick();
  requests[0].reply.resolve(settingsFor("acct_A"));
  await saving;
  assert.deepEqual(requests.map(request => request.account), ["acct_A"]);
  assert.equal(state.settings?.selected_account_ref, "acct_A");
  assert.equal(api.scopedMessage(state.notice!), "저장했습니다. 보유종목 비용 평가에 반영됩니다.");
  assert.deepEqual(state.unconfirmed, {}); // the successful reload confirmed the saved row
});

test("SW-P6-F1 a save whose reload fails marks that row saved but not reconfirmed", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  const saving = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  patches[0].reply.resolve({ pricing_revision: "r2" });
  await tick();
  requests[0].reply.reject(new ApiError(503, "unavailable"));
  await saving;
  assert.deepEqual(state.unconfirmed, { acct_A: ["row-acct_A"] });
  assert.equal(state.loadError, "비용 설정 조회 실패");
  assert.match(source.getFullText(), /저장 후 조회 실패 · 다시 조회해 주세요/);
});

test("SW-P6-F1 account options use the portfolio display names, not internal refs", () => {
  const option = source.getFullText().match(/<option key=\{account\.account_ref\}[^\n]*<\/option>/);
  assert.ok(option && option[0].includes("labelsRef.current.get(account.account_ref)") && !option[0].includes("{account.account_ref}</option>"));
  assert.deepEqual([...stableAccountLabels(settingsFor("").accounts).values()], ["한국투자증권 · 계좌 1", "키움증권 · 계좌 1"]);
});

test("SW-P6 D37 a failed first load shows a status and the retry loads again", async () => {
  const { state, requests, api } = panel();
  void api.load("");
  requests[0].reply.reject(new ApiError(503, "pricing settings runtime unavailable"));
  await tick();
  assert.equal(state.loadError, "비용 설정 조회 실패");
  assert.equal(state.loading, false);
  void api.load(api.selectedRef.current); // 다시 조회
  assert.equal(state.loadError, "");
  requests[1].reply.resolve(settingsFor(""));
  await tick();
  assert.ok(state.settings);
  assert.equal(state.loadError, "");
  const retry = source.getFullText().match(/<button[^>]*onClick=\{\(\) => void load\(selectedRef\.current\)\}>다시 조회<\/button>/);
  assert.ok(retry && !retry[0].includes("selectedAccount"), "retry button stays usable without any account option");
});

test("SW-P6 D37 a network failure shows no raw browser text", async () => {
  const { state, requests, api } = panel();
  void api.load("");
  requests[0].reply.reject(new TypeError("Failed to fetch"));
  await tick();
  assert.equal(state.loadError, "비용 설정 조회 실패");
});

// SW-P6-F2 ST-02·ST-03·ST-05: rows say what an exclusion means for the user, not the gateway's internal state.
test("SW-P6-F2 excluded rows show user wording instead of internal badges", async () => {
  const { pricingCalculationText, pricingEditNote } = await import("./PricingSettingsPanel");
  const internal = ["과세 유형 확인 전 계산 보류", "시장 일정 · 지원 증권사 고객 비용 미적용", "미검증 · 계산 미사용"];
  const legacy = (calculation_badge: string) => ({ calculation_badge });
  for (const badge of internal) assert.doesNotMatch(pricingCalculationText(legacy(badge)), /계산에서 제외|보류|미적용|미사용/, badge); // older gateway without codes: short user wording
  assert.equal(pricingCalculationText(legacy("계산 사용")), "계산에 사용"); // control: applied rows stay applied
  assert.equal(pricingCalculationText(legacy("새 서버 상태")), "—"); // unknown badges are shown as received
  // SW-P6-F6: codes decide the meaning even when the badge string differs.
  assert.equal(pricingCalculationText({ calculation_badge: "다른 문구", calculation_badge_code: "commission_only_tax_unavailable" }), "수수료 적용");
  const row = (owner: string, editable = false) => ({ owner_array: owner, editable, default: {} }) as unknown as Parameters<typeof pricingEditNote>[0];
  assert.equal(pricingEditNote(row("market_charges"), true), "세금·제도 비용 · 변경 불가"); // US TAF is a fee, not a tax row
  assert.equal(pricingEditNote(row("broker_pricing"), false), "계좌 선택 후 변경");
  assert.equal(pricingEditNote(row("broker_pricing"), true), "다른 증권사용");
});

test("SW-P6-F4 B1 two saves whose reloads both fail keep both rows unconfirmed until a successful load", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  for (const [index, rowID] of ["row-acct_A", "row-2"].entries()) {
    const saving = api.saveRow({ row_id: rowID });
    await tick();
    patches[index].reply.resolve({ pricing_revision: `r${index}` });
    await tick();
    requests[index].reply.reject(new ApiError(503, "unavailable"));
    await saving;
  }
  assert.deepEqual(state.unconfirmed, { acct_A: ["row-acct_A", "row-2"] });
  void api.load("acct_A"); // 다시 조회 succeeds
  requests[2].reply.resolve(settingsFor("acct_A"));
  await tick();
  assert.deepEqual(state.unconfirmed, {});
});

test("SW-P6-F4 B1 control: another account's successful load keeps A's unconfirmed rows", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  const saving = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  patches[0].reply.resolve({ pricing_revision: "r1" });
  await tick();
  requests[0].reply.reject(new ApiError(503, "unavailable"));
  await saving;
  api.selectAccount("acct_B");
  requests[1].reply.resolve(settingsFor("acct_B"));
  await tick();
  assert.deepEqual(state.unconfirmed, { acct_A: ["row-acct_A"] });
});

test("SW-P6-F4 N1 a success notice left while switching to B names the account it belongs to", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  const saving = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  patches[0].reply.resolve({ pricing_revision: "r1" });
  await tick(); // notice set, reload of A in flight
  api.selectAccount("acct_B");
  requests[1].reply.resolve(settingsFor("acct_B"));
  requests[0].reply.resolve(settingsFor("acct_A")); // late A answer is ignored
  await saving;
  assert.equal(state.selectedAccount, "acct_B");
  assert.equal(panel("acct_B").api.scopedMessage(state.notice!), "한국투자증권 · 계좌 1 · 저장했습니다. 보유종목 비용 평가에 반영됩니다.");
});

test("SW-P6-F5 a rediscovery started before the save does not confirm it, even when it auto-selects that account", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  const saving = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  api.selectAccount(""); // 계좌 선택 → rediscovery in flight
  patches[0].reply.resolve({ pricing_revision: "r1" });
  await saving; // selection is "" so the write does not reload
  requests[0].reply.resolve(settingsFor("acct_A")); // pre-save answer; single account auto-selected
  await tick();
  assert.equal(state.selectedAccount, "acct_A");
  assert.deepEqual(state.unconfirmed, { acct_A: ["row-acct_A"] });
});

test("SW-P6-F5 control: a load started after the save confirms it", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  const saving = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  api.selectAccount("");
  patches[0].reply.resolve({ pricing_revision: "r1" });
  await saving;
  void api.load(api.selectedRef.current); // 다시 조회 after the save supersedes the earlier answer
  requests[0].reply.resolve(settingsFor("acct_A"));
  requests[1].reply.resolve(settingsFor("acct_A"));
  await tick();
  assert.deepEqual(state.unconfirmed, {});
});

test("SW-P6-F6 an unconfirmed account list keeps the loaded table and says only 계좌 목록 미확인", async () => {
  const { state, requests, api } = panel();
  void api.load("");
  requests[0].reply.resolve(settingsFor(""));
  await tick();
  void api.load(api.selectedRef.current); // 다시 조회
  requests[1].reply.reject(new ApiError(503, "계좌 목록 조회 실패", { code: "accounts_unavailable", accounts_status: "unavailable" }));
  await tick();
  assert.equal(state.loadError, "계좌 목록 조회 실패");
  assert.ok(state.settings, "default rate table stays");
  assert.equal(api.selectedRef.current, ""); // not turned into an empty account list
});

test("SW-P6-F7 an unavailable account list still shows the rate table and says 계좌 목록 미확인", async () => {
  const { pricingAccountListNote } = await import("./PricingSettingsPanel");
  const { state, requests, api } = panel();
  void api.load("");
  requests[0].reply.resolve({ ...settingsFor(""), accounts: [], accounts_status: "unavailable" });
  await tick();
  const loaded = state.settings as unknown as Parameters<typeof pricingAccountListNote>[0] & { rows: unknown[] };
  assert.equal(loaded.rows.length, 1); // table rows kept for display
  assert.equal(state.loadError, "");
  assert.equal(pricingAccountListNote(loaded), "계좌 목록 조회 실패");
  assert.equal(pricingAccountListNote({ accounts: [], accounts_status: "available" }), "계좌 0개"); // control: a confirmed empty list
});

// SW-P6-F8: the rate table and account-specific editing are separate conditions.
function shownTable(selectedAccount: string, settings: Record<string, unknown>) {
  const names = ["accountConfirmed", "selectedSettings", "rows"];
  const body = names.map(declaration).join("\n") + "\nreturn { rows, accountConfirmed };";
  const out = ts.transpileModule(body, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;
  return new Function("useMemo", "selectedAccount", "settings", out)((factory: () => unknown) => factory(), selectedAccount, settings) as { rows: unknown[]; accountConfirmed: boolean };
}
const editCondition = (() => {
  let found = "";
  const visit = (node: ts.Node) => {
    if (!found && ts.isPropertyAssignment(node) && node.name.getText(source) === "edit" && ts.isConditionalExpression(node.initializer)) found = node.initializer.condition.getText(source);
    else ts.forEachChild(node, visit);
  };
  visit(source);
  return found;
})();

test("SW-P6-F8 an unavailable account list shows the default rows under a selected account but locks editing", () => {
  const unavailable = { accounts: [], accounts_status: "unavailable", rows: [{ row_id: "kis.kr.stock.krx", editable: true }], warnings: [] };
  const shown = shownTable("acct_A", unavailable);
  assert.ok(shown.rows.length >= 1);
  assert.equal(shown.accountConfirmed, false);
  assert.match(editCondition, /^accountConfirmed && /); // the row editor needs the confirmed account
});

test("SW-P6-F8 control: an available answer for A shows A's rows and allows editing", () => {
  const shown = shownTable("acct_A", { ...settingsFor("acct_A"), accounts_status: "available" });
  assert.deepEqual(shown.rows, [{ row_id: "row-acct_A" }]);
  assert.equal(shown.accountConfirmed, true);
});

// SW-P6-F9: the user's own rate is typed in percent and stored as a ratio.
test("SW-P6-F9 a rate typed as 0.0036396 (%) is saved as the ratio 0.000036396", async () => {
  const { patches, api } = panel("acct_A");
  void api.saveRow({ row_id: "row-pct" });
  await tick();
  assert.deepEqual(patches[0].patch, { "/notional_rate": "0.000036396" });
});

test("SW-P6-F9 control: defaults show in percent and an out-of-range percent is not sent", async () => {
  assert.equal(ratioToPercent("0.00015"), "0.015");
  const { state, patches, api } = panel("acct_A");
  await api.saveRow({ row_id: "row-bad" });
  assert.equal(patches.length, 0);
  assert.deepEqual(state.error, { account: "acct_A", text: "요율은 0 이상 100 미만의 퍼센트 숫자로 입력하세요." });
  const panelText = source.getFullText() + readFileSync(new URL("./pricing-display.ts", import.meta.url), "utf8");
  for (const banned of ["보수적", "가정", "미상", "BanKIS", "소수 비율", "비공식 출처", "요율 유형 미지정"]) assert.ok(!panelText.includes(banned), banned);
});

// SW-P6-F10: "직접 입력" follows the gateway's override marker, not a value comparison.
test("SW-P6-F10 a saved rate equal to the default is still an own-account rate with 기본값으로", async () => {
  const { pricingOverridden } = await import("./PricingSettingsPanel");
  const base = { notional_rate: "0.00015", resolution_status: "verified" } as PricingChargeFields;
  assert.equal(pricingOverridden({ current: { ...base, resolution_status: "user_asserted" } }), true);
});

test("SW-P6-F10 control: a default row is not marked, and 99.9999999999999999% is accepted", async () => {
  const { pricingOverridden } = await import("./PricingSettingsPanel");
  const base = { notional_rate: "0.00015", resolution_status: "verified" } as PricingChargeFields;
  assert.equal(pricingOverridden({ current: base }), false);
  assert.equal(percentToRatio("99.9999999999999999"), "0.999999999999999999");
  assert.equal(percentToRatio("100.0"), null);
});

// SW-P6-F11: a saved override (gateway user_override, SW-P22-F3) is shown and restorable whatever the current value's source.
const overrideRow = (current: PricingChargeFields | null, user_override?: Record<string, string> | null) =>
  ({ owner_array: "broker_pricing", default: { notional_rate: "0.00015", currency: "KRW" }, current, ...(user_override === undefined ? {} : { user_override }) }) as unknown as PricingSettingsRow;
test("SW-P6-F11 a saved rate stays visible and restorable when an observed rate or a tax gate hides it", async () => {
  const { pricingOverridden, pricingOverrideText } = await import("./PricingSettingsPanel");
  const observed = overrideRow({ notional_rate: "0.0002", resolution_status: "observed" } as PricingChargeFields, { "/notional_rate": "0.0001" });
  assert.equal(pricingOverridden(observed), true); // ①
  assert.equal(pricingOverrideText(observed), "직접 입력 0.01% · 현재 계좌 요율 적용");
  const taxGated = overrideRow(null, { "/notional_rate": "0.0001" }); // ② LS/Toss ETF/ETN: current null
  assert.equal(pricingOverridden(taxGated), true);
  assert.equal(pricingOverrideText(taxGated), "직접 입력 0.01%");
});

test("SW-P6-F11 control: no saved override shows nothing; an older gateway without the field keeps the status rule", async () => {
  const { pricingOverridden, pricingOverrideText } = await import("./PricingSettingsPanel");
  const asserted = { notional_rate: "0.0001", resolution_status: "user_asserted" } as PricingChargeFields;
  assert.equal(pricingOverridden(overrideRow(asserted, null)), false);
  assert.equal(pricingOverrideText(overrideRow(asserted, null)), "");
  assert.equal(pricingOverridden(overrideRow(asserted)), true); // field absent → resolution_status
  assert.equal(pricingOverrideText(overrideRow(asserted)), "직접 입력 0.01%");
});

// SW-P6-F12: with the override applied (gateway SW-P22-F4: override > observed > official) no source suffix.
test("SW-P6-F12 an applied override with an observed rate on the account shows only 직접 입력", async () => {
  const { pricingOverrideText } = await import("./PricingSettingsPanel");
  const applied = overrideRow({ notional_rate: "0.0001", resolution_status: "user_asserted" } as PricingChargeFields, { "/notional_rate": "0.0001" });
  assert.equal(pricingOverrideText(applied), "직접 입력 0.01%");
});

test("SW-P6-F12 control: an override not applied names the source that is", async () => {
  const { pricingOverrideText } = await import("./PricingSettingsPanel");
  const notApplied = overrideRow({ notional_rate: "0.00015", resolution_status: "verified" } as PricingChargeFields, { "/notional_rate": "0.0001" });
  assert.equal(pricingOverrideText(notApplied), "직접 입력 0.01% · 현재 기본 요율 적용");
});


test("SW-INT2: a lost save response stays unconfirmed while a conflict is a rejection", async () => {
  for (const [cause, expected] of [
    [new TypeError("network response lost"), "저장 결과를 확인하지 못했습니다. 다시 조회해 주세요"],
    [new ApiError(503, "upstream error"), "저장 결과를 확인하지 못했습니다. 다시 조회해 주세요"],
    [new ApiError(409, "conflict"), "저장 실패 · 다시 조회 후 시도"],
  ] as const) {
    const { state, requests, patches, api } = panel("acct_A");
    const saving = api.saveRow({ row_id: "row-acct_A" });
    await tick();
    patches[0].reply.reject(cause);
    await saving;
    assert.deepEqual(state.error, { account: "acct_A", text: expected });
    assert.equal(requests.length, 0);
    assert.equal(state.busy, false);
  }
});

test("WTS-33 a lost save response marks the row write_unconfirmed and survives a load started before the write", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  void api.load("acct_A"); // started before the write
  const saving = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  patches[0].reply.reject(new TypeError("network response lost"));
  await saving;
  assert.deepEqual(state.writeUnconfirmed, { acct_A: ["row-acct_A"] });
  assert.equal(state.loadError, "");
  requests[0].reply.resolve(settingsFor("acct_A")); // pre-write load answer
  await tick();
  assert.deepEqual(state.writeUnconfirmed, { acct_A: ["row-acct_A"] }); // not cleared by an older query
  void api.load("acct_A"); // 다시 조회 started after the write
  requests[1].reply.resolve(settingsFor("acct_A"));
  await tick();
  assert.deepEqual(state.writeUnconfirmed, {}); // the newer query confirms the account
  assert.match(source.getFullText(), /저장 결과 미확인 · 다시 조회해 주세요/);
  // Both texts stay distinct: a failed reload is not the same as a lost save.
  assert.match(source.getFullText(), /저장 후 조회 실패 · 다시 조회해 주세요/);
});

test("WTS-33 control: a 409/403 rejection and a pre-send challenge failure leave no write_unconfirmed", async () => {
  for (const status of [409, 403]) {
    const { state, patches, api } = panel("acct_A");
    const saving = api.saveRow({ row_id: "row-acct_A" });
    await tick();
    patches[0].reply.reject(new ApiError(status, "rejected"));
    await saving;
    assert.deepEqual(state.writeUnconfirmed, {}, `status ${status}`);
  }
  const { state, patches, api } = panel("acct_A", { issueOperatorChallenge: async () => { throw new ApiError(503, "challenge unavailable"); } });
  await api.saveRow({ row_id: "row-acct_A" });
  assert.equal(patches.length, 0); // never sent
  assert.deepEqual(state.writeUnconfirmed, {});
});

test("WTS-33 a later successful save clears the lost-response marker even when its reload fails", async () => {
  const { state, requests, patches, api } = panel("acct_A");
  const first = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  patches[0].reply.reject(new TypeError("network response lost"));
  await first;
  assert.deepEqual(state.writeUnconfirmed, { acct_A: ["row-acct_A"] });
  const second = api.saveRow({ row_id: "row-acct_A" });
  await tick();
  patches[1].reply.resolve({ pricing_revision: "r2" });
  await tick(); // the save is confirmed and its reload starts
  requests[0].reply.reject(new ApiError(503, "unavailable"));
  await second;
  // The confirmed write is no longer "저장 결과 미확인"; only the failed reload remains.
  assert.deepEqual(state.writeUnconfirmed, {});
  assert.deepEqual(state.unconfirmed, { acct_A: ["row-acct_A"] });
  assert.equal(state.loadError, "비용 설정 조회 실패");
  assert.equal(state.error, null);
});

test("SW-INT2 원장 115: a KIS row for the other account type says it is not applied", async () => {
  const { pricingAccountTypeNote } = await import("./PricingSettingsPanel");
  assert.equal(pricingAccountTypeNote({ broker: "kis", account_type: "bankis_direct" }, "branch_managed"), "이 계좌 유형 미적용");
  assert.equal(pricingAccountTypeNote({ broker: "kis", account_type: "branch_managed" }, "branch_managed"), "");
  assert.equal(pricingAccountTypeNote({ broker: "kis", account_type: "any" }, "branch_managed"), "");
  assert.equal(pricingAccountTypeNote({ broker: "toss", account_type: "bankis_direct" }, "branch_managed"), "");
});

test("SW-INT2 원장 120: a Toss ETF row without a rate asks for direct input", async () => {
  const { pricingInputNeededNote } = await import("./PricingSettingsPanel");
  const row = (over: Record<string, unknown> = {}) => ({ broker: "toss", instrument_type: "ETF", editable: true, calculation_badge: "", calculation_badge_code: "unverified", current: null, user_override: null, ...over }) as unknown as Parameters<typeof pricingInputNeededNote>[0];
  assert.equal(pricingInputNeededNote(row()), "직접 입력 필요");
  assert.equal(pricingInputNeededNote(row({ user_override: { "/notional_rate": "0.001" } })), "");
  assert.equal(pricingInputNeededNote(row({ instrument_type: "stock" })), "");
});

// N14-G account-reference key rotation: a locked fingerprint is a user-facing
// state, not a generic save failure, and all write controls stay off.
test("N14-G a 423 write is reported as a key-mismatch lock", async () => {
  const { writeFailureText } = await import("./PricingSettingsPanel");
  assert.equal(writeFailureText(new ApiError(423, "locked")), "키 불일치로 설정이 잠겨 있어 저장할 수 없습니다");
  assert.equal(writeFailureText(new ApiError(409, "conflict")), "저장 실패 · 다시 조회 후 시도"); // control
});

test("N14-G writes_locked shows a banner and disables all four write controls", () => {
  const text = source.getFullText();
  assert.match(text, /const writesLocked = !!settings\?\.writes_locked;/);
  assert.match(text, /\{writesLocked \? <p role="alert"[^>]*data-testid="pricing-writes-locked-note"/);
  assert.equal((text.match(/disabled=\{[^}]*writesLocked/g) ?? []).length, 4);
  assert.match(text, /계좌 식별 키가 변경되어 비용 설정 저장이 잠겼습니다/);
});

test("N14-G control: writes_locked=false derives no banner", () => {
  const text = source.getFullText();
  const expression = text.match(/const writesLocked = ([^;]+);/)?.[1];
  assert.ok(expression, "writesLocked derivation");
  const derive = new Function("settings", `return ${expression};`) as (settings: unknown) => boolean;
  assert.equal(derive(null), false);
  assert.equal(derive({ writes_locked: false }), false);
  assert.equal(derive({ writes_locked: true }), true);
});
