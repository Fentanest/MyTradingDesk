import assert from "node:assert/strict";
import test from "node:test";
import fs from "node:fs";
import ts from "typescript";

import {
  formatOperatorError,
  issueOperatorChallenge,
  manualCredentialTarget,
  validateCredentialNow,
} from "./system-status";
import { ApiError } from "./client";

test("operator calls keep bearer in headers and bind credential validation challenge", async (t) => {
  const originalFetch = globalThis.fetch;
  const captured: Array<{ url: URL; headers: Headers; body: Record<string, unknown> }> = [];
  t.after(() => { globalThis.fetch = originalFetch; });
  globalThis.fetch = async (input, init) => {
    captured.push({
      url: new URL(String(input)),
      headers: new Headers(init?.headers),
      body: JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>,
    });
    return new Response(JSON.stringify({
      challenge_id: "challenge-1",
      expires_at: "2026-09-02T00:01:00Z",
      ttl_seconds: 60,
      request_id: "request-1",
      deduplicated: false,
    }), { status: 200, headers: { "content-type": "application/json" } });
  };

  const scope = { request_id: "kis" };
  await issueOperatorChallenge("memory-only-token", {
    operation_class: "credential_validation",
    scope,
    idempotency_key: "credential-test-001",
  });
  await validateCredentialNow(
    "memory-only-token", "kis", "credential-test-001", "challenge-1",
  );

  assert.deepEqual(captured.map((item) => item.url.pathname), [
    "/api/system/ops/challenges",
    "/api/system/ops/credentials/kis/validate",
  ]);
  assert.ok(captured.every((item) => item.headers.get("authorization") === "Bearer memory-only-token"));
  assert.deepEqual(captured[0]?.body, {
    operation_class: "credential_validation",
    scope,
    idempotency_key: "credential-test-001",
  });
  assert.deepEqual(captured[1]?.body, {
    idempotency_key: "credential-test-001",
    challenge_id: "challenge-1",
  });
  assert.ok(captured.every((item) => !item.url.toString().includes("memory-only-token")));
});

test("manual validation maps only reviewed read-only targets and excludes Kiwoom", () => {
  assert.equal(manualCredentialTarget("kis:prod"), "kis");
  assert.equal(manualCredentialTarget("sec-client-identity"), "sec-client-identity");
  assert.equal(manualCredentialTarget("kiwoom:prod"), null);
  assert.equal(manualCredentialTarget("unknown"), null);
});

test("E-CTL error renderer exposes only the typed error coordinates", () => {
  const rendered = formatOperatorError(new ApiError(409, "raw response must stay hidden", {
    error: {
      code: "invalid_transition",
      category: "state_conflict",
      message: "paused 상태에서만 재개할 수 있습니다.",
      resumable: true,
      raw_body: "credential=must-not-render",
    },
  }));

  // SW-P16-F1: 내부 코드 좌표([code / category])는 화면에 내지 않는다. 한국어 안내 문장만 남긴다.
  assert.equal(rendered, "paused 상태에서만 재개할 수 있습니다. · 재개 가능");
  assert.ok(!rendered.includes("raw response"));
  assert.ok(!rendered.includes("credential"));
  assert.ok(!rendered.includes("invalid_transition"));
});

test("operator errors replace English server text and browser errors with user wording", () => {
  assert.equal(
    formatOperatorError(new ApiError(401, "Unauthorized", { error: { code: "operator_token_invalid", message: "operator token is invalid" } })),
    "운영자 인증에 실패했습니다. 토큰을 확인해 주세요.",
  );
  assert.equal(formatOperatorError(new ApiError(503, "Service Unavailable", { message: "upstream timeout" })), "서버가 요청을 처리하지 못했습니다.");
  assert.equal(formatOperatorError(new TypeError("Failed to fetch")), "서버에 연결하지 못했습니다.");
});


test("system status refresh preserves last facts on failure and recovers on success", async () => {
  const source = fs.readFileSync(new URL("../../components/system/SystemStatusPanel.tsx", import.meta.url), "utf8");
  const anchor = "const refresh = useCallback(";
  const start = source.indexOf(anchor) + anchor.length;
  const end = source.indexOf("}, []);", start) + 1;
  assert.ok(start >= anchor.length && end > start, "actual system refresh selected");
  const js = ts.transpile(`const extracted = ${source.slice(start, end)};`, { target: ts.ScriptTarget.ES2022 }).replace(/^const extracted = /, "return ");
  const fixture = { status: "ok", checked_at: "2026-09-04T00:00:00Z", services: [] };
  let status: unknown;
  let error = "";
  let failure = false;
  const refresh = new Function("getSystemStatus", "setStatus", "setReadError", "messageOf", js)(
    async () => { if (failure) throw Error("transport outage"); return fixture; },
    (value: unknown) => { status = value; },
    (value: string) => { error = value; },
    (cause: Error) => cause.message,
  );
  await refresh();
  assert.deepEqual(status, fixture);
  failure = true;
  await refresh();
  assert.deepEqual(status, fixture, "last facts remain unchanged on read failure");
  assert.equal(error, "transport outage");
  failure = false;
  await refresh();
  assert.deepEqual(status, fixture);
  assert.equal(error, "");
});
