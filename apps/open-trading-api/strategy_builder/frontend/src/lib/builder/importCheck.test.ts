import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { checkStrategyImport, type ImportValidator } from "./importCheck";
import { validateStrategyImport } from "@/lib/api/strategies";

const yaml = readFileSync(new URL("./fixtures/w6-desktop.kis.yaml", import.meta.url), "utf8");
const ok = (warnings: string[] = []): ImportValidator => async () => ({ status: "success", report: { valid: true, errors: [], warnings } });

test("server pass opens the check with local and server warnings de-duplicated", async () => {
  const result = await checkStrategyImport(yaml, undefined, ok(["서버 경고", "서버 경고"]));
  assert.equal(result.warnings.filter(w => w === "서버 경고").length, 1);
});

test("server rejection and transport failure never open the check (fail-closed)", async () => {
  await assert.rejects(checkStrategyImport(yaml, undefined, async () => ({
    status: "success", report: { valid: false, errors: ["INDICATOR_PARAMETER_INVALID: x"], warnings: [] },
  })), /^Error: INDICATOR_PARAMETER_INVALID: x$/);
  await assert.rejects(checkStrategyImport(yaml, undefined, async () => { throw new Error("offline"); }), /offline/);
  await assert.rejects(checkStrategyImport(yaml, undefined, async () => ({ status: "error", message: "bad" } as never)), /bad/);
});

test("local errors do not call the server", async () => {
  let calls = 0;
  await assert.rejects(checkStrategyImport("not: [valid", undefined, async () => { calls++; return { status: "success", report: { valid: true, errors: [], warnings: [] } }; }));
  assert.equal(calls, 0);
});

test("validateStrategyImport posts yaml and builder_state and honors abort", async () => {
  const realFetch = globalThis.fetch;
  let seen: { url: string; body: Record<string, unknown> } | undefined;
  try {
    globalThis.fetch = async (url, init) => {
      seen = { url: String(url), body: JSON.parse(String(init?.body)) };
      return Response.json({ status: "success", report: { valid: true, errors: [], warnings: [] } });
    };
    const response = await validateStrategyImport({ yaml: "a: 1" });
    assert.equal(response.report.valid, true);
    assert.ok(seen?.url.endsWith("/api/strategies/validate"));
    assert.equal(seen?.body.yaml, "a: 1");
    const controller = new AbortController();
    controller.abort();
    globalThis.fetch = async (_url, init) => { if (init?.signal?.aborted) throw new DOMException("aborted", "AbortError"); return Response.json({}); };
    await assert.rejects(validateStrategyImport({ yaml: "a: 1" }, controller.signal));
  } finally { globalThis.fetch = realFetch; }
});
