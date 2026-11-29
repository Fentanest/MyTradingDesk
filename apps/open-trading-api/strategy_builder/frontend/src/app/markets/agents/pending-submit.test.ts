import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { createPendingStore, pendingSubmits } from "./pending-submit";
import type { TradingAgentsCreateRunRequest } from "@/lib/api/trading-agents";

// 요구 11(복원): 브라우저 저장소에는 보류 요청 입력만 남고 운영자 토큰·인증값은 남지 않는다.
// 원문: 85191759^ tests/architecture/agents_execution_wiring.py (pending 저장 단언을 실제 저장 값으로 검사).
test("pending submit store writes request input only, never credentials, and never localStorage", () => {
  const written: Record<string, string> = {};
  const store = { getItem: (k: string) => written[k] ?? null, setItem: (k: string, v: string) => void (written[k] = v) };
  const pending = createPendingStore(() => store, () => "id-1", () => 1000);
  const payload = { ticker: "AAPL", analysts: ["market"], client_request_id: "x" } as unknown as TradingAgentsCreateRunRequest;
  const p = pending.newPending(payload, "AAPL");
  pending.markAttempt(p);
  const raw = Object.values(written).join("");
  assert.ok(raw.includes("AAPL"));
  for (const marker of ["Authorization", "Bearer", "operator", "password", "secret"]) {
    assert.equal(raw.toLowerCase().includes(marker.toLowerCase()), false, marker);
  }
  const reloaded = createPendingStore(() => store);
  assert.equal(reloaded.list().length, 1);
  pending.resolve("id-1");
  assert.equal(JSON.parse(Object.values(written)[0]) && Object.keys(JSON.parse(Object.values(written)[0])).length, 0);
});

// 요구 11(복원) — 제품이 실제로 고르는 저장소: 화면이 쓰는 pendingSubmits 는 sessionStorage 만 쓰고 localStorage 는 건드리지 않는다.
// (주입한 가짜 저장소만 보면 제품의 sessionStore() 선택 변경을 못 잡는다.)
test("product pendingSubmits writes to sessionStorage only, never localStorage, and holds no credentials", () => {
  const mk = () => { const m = new Map<string, string>(); return { m, api: { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) } }; };
  const session = mk(), local = mk();
  const g = globalThis as unknown as { window?: unknown };
  const previous = g.window;
  g.window = { sessionStorage: session.api, localStorage: local.api };
  try {
    const payload = { ticker: "AAPL", analysts: ["market"] } as unknown as TradingAgentsCreateRunRequest;
    const p = pendingSubmits.newPending(payload, "AAPL");
    pendingSubmits.markAttempt(p);
    assert.ok([...session.m.values()].join("").includes("AAPL"), "pending record must reach sessionStorage");
    assert.equal(local.m.size, 0, "localStorage must never be written");
    const raw = [...session.m.values()].join("").toLowerCase();
    for (const marker of ["authorization", "bearer", "operator", "password"]) assert.equal(raw.includes(marker), false, marker);
    pendingSubmits.resolve(p.id);
  } finally {
    g.window = previous;
  }
});
