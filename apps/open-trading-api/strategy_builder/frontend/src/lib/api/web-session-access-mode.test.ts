import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { checkWebSession, getWebSessionView } from "./web-session";

// 모듈 수준 세션이라 단독 파일에서 순서대로 확인한다.
test("/auth/status 의 access_mode·public_origin 을 읽고, 없으면 null 로 둔다", async (t) => {
  let body: Record<string, unknown> = {};
  t.mock.method(globalThis, "fetch", async () => Response.json({ configured: true, authenticated: true, ...body }));

  body = { access_mode: "lan", public_origin: "http://192.168.10.20:8080" };
  await checkWebSession();
  assert.deepEqual(getWebSessionView(), { state: "authenticated", expiresAt: null, accessMode: "lan", publicOrigin: "http://192.168.10.20:8080" });

  body = { access_mode: "domain", public_origin: "https://wts.example" };
  await checkWebSession();
  assert.deepEqual(getWebSessionView(), { state: "authenticated", expiresAt: null, accessMode: "domain", publicOrigin: "https://wts.example" });

  body = { access_mode: "weird", public_origin: "" };
  await checkWebSession();
  assert.deepEqual(getWebSessionView(), { state: "authenticated", expiresAt: null, accessMode: null, publicOrigin: null });

  body = {};
  await checkWebSession();
  assert.deepEqual(getWebSessionView(), { state: "authenticated", expiresAt: null, accessMode: null, publicOrigin: null });
});
