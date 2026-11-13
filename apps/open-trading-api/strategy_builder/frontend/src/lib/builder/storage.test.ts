import "@/test-support/network-isolation";
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { loadAllStrategies, saveStrategy } from "./storage";
import { parseYamlToBuilderState } from "./yamlImporter";
import { normalizeDocument } from "./yamlNormalization";
import { buildYamlString } from "./yamlSerializer";
import yaml from "js-yaml";

const state = parseYamlToBuilderState(readFileSync(new URL("./fixtures/w6-desktop.kis.yaml", import.meta.url), "utf8")).state;
const original = { id: "existing", name: state.metadata.name, state, createdAt: "2026-11-01", updatedAt: "2026-11-01" };
test("GET failure after cached read cannot import or write a fallback list", async () => {
 const requests: string[] = [];
 const realFetch = globalThis.fetch;
 const previousStorage = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
 const cache = new Map([["kis2_custom_strategies", JSON.stringify([original])]]);
 Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
  getItem: (key: string) => cache.get(key) ?? null,
  setItem: (key: string, value: string) => cache.set(key, value),
 } });
 try {
  globalThis.fetch = async (_url, init) => { requests.push(init?.method || "GET"); return new Response("unavailable", { status: 503 }); };
  assert.deepEqual(await loadAllStrategies(), [JSON.parse(JSON.stringify(original))]);
  await assert.rejects(saveStrategy(state));
  assert.deepEqual(requests, ["GET", "GET"]);
  assert.equal(cache.get("kis2_custom_strategies"), JSON.stringify([original]));
 } finally {
  globalThis.fetch = realFetch;
  if (previousStorage) Object.defineProperty(globalThis, "localStorage", previousStorage);
  else Reflect.deleteProperty(globalThis, "localStorage");
 }
});
test("50 stored strategies reject addition before any mutation; no record removed", async () => {
 const realFetch = globalThis.fetch; const records = Array.from({ length: 50 }, (_, i) => ({ ...original, id: `old_${i}` }));
 const before = JSON.stringify(records); const methods: string[] = [];
 try {
  globalThis.fetch = async (_url, init) => { methods.push(init?.method || "GET"); return Response.json({ status: "success", data: { strategies: records } }); };
  await assert.rejects(saveStrategy(state), /50개/);
  assert.deepEqual(methods, ["GET"]); assert.equal(JSON.stringify(records), before);
 } finally { globalThis.fetch = realFetch; }
});
test("W4 file/clipboard semantics survive confirmed save and reload; server ID remains", async () => {
 const realFetch = globalThis.fetch; let stored = [original];
 try {
  globalThis.fetch = async (_url, init) => {
   if (init?.method === "POST") {
    const body = JSON.parse(String(init.body)); assert.ok(body.strategy); assert.equal(body.strategies, undefined);
    stored = [...stored, body.strategy];
   }
   return Response.json({ status: "success", data: { strategies: stored } });
  };
  for (const fixture of ["desktop", "mobile"]) {
   const source = readFileSync(new URL(`./fixtures/w6-${fixture}.kis.yaml`, import.meta.url), "utf8");
   const parsed = parseYamlToBuilderState(source); assert.deepEqual(parsed.validationErrors, []);
   const saved = await saveStrategy(parsed.state);
   assert.deepEqual((await loadAllStrategies()).find(s => s.id === saved.id)?.state, JSON.parse(JSON.stringify(parsed.state)));
   // Same common normalization before and after the volume roundtrip.
   const expected = normalizeDocument(yaml.load(source) as never);
   const received = normalizeDocument(yaml.load(buildYamlString(saved.state)) as never);
   assert.deepEqual(received.strategy, expected.strategy);
   assert.deepEqual(received.risk, expected.risk);
  }
  assert.deepEqual(stored[0], original);
 } finally { globalThis.fetch = realFetch; }
});
