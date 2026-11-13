import "@/test-support/network-isolation";
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { parseYamlToBuilderState } from "./yamlImporter";
import { storedStrategyForExecution } from "./execution";
import { buildWatchBotJobRequest } from "@/lib/watch-bot/job-payload";
import { resolveWatchBotStrategyInfo } from "@/lib/watch-bot-strategy";
import { buildInitialFormState } from "@/components/board/watch-bot/useWatchBotJobFormState";
import { executeStrategy } from "@/lib/api/strategies";

test("imported W4 tree and typed overrides reach preview and disabled job payload; existing job restores", async () => {
 const state = parseYamlToBuilderState(readFileSync(new URL("./fixtures/w6-desktop.kis.yaml", import.meta.url), "utf8")).state;
 const stored = { id: "volume-id", name: state.metadata.name, state, createdAt: "2026-11-09", updatedAt: "2026-11-09" };
 const strategy = storedStrategyForExecution(stored);
 assert.equal(strategy.params.find(p => p.name === "threshold")?.default, 25);
 const params = { threshold: 30, source: "close" };
 const realFetch = globalThis.fetch; let preview: Record<string, unknown> | undefined;
 try {
  globalThis.fetch = async (_url, init) => { preview = JSON.parse(String(init?.body)); return Response.json({ status: "success", results: [], logs: [] }); };
  await executeStrategy(strategy.id, ["005930"], params, strategy.builder_state, "1d");
  assert.deepEqual(preview?.builder_state, JSON.parse(JSON.stringify(state))); assert.deepEqual(preview?.params, params);
 } finally { globalThis.fetch = realFetch; }
 const values = { ...buildInitialFormState(), jobName: "W6 mock", stocks: [{ code: "005930", name: "삼성전자", market: "kr" as const }], marketSession: "J" };
 const payload = buildWatchBotJobRequest({ kind: "dry-run", values, strategy, params, enabled: false, liveConfirmed: false });
 assert.equal(payload.enabled, false); assert.deepEqual(payload.builder_state, state); assert.deepEqual(payload.params, params);
 const fallback = resolveWatchBotStrategyInfo([], { strategy_id: "old_workspace_id", strategy_kind: "workspace", builder_state: state });
 assert.equal(fallback.strategy.id, "old_workspace_id"); assert.deepEqual(fallback.strategy.builder_state, state);
 const backend = { ...strategy, id: "server-id", source: "backend" as const, isLocal: false, builder_state: undefined };
 const serverPayload = buildWatchBotJobRequest({ kind: "dry-run", values, strategy: backend, params, enabled: false, liveConfirmed: false });
 assert.equal(serverPayload.strategy_id, "server-id"); assert.equal(serverPayload.builder_state, undefined);
});
