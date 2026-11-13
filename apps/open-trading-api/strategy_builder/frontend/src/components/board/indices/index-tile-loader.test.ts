import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { INDEX_TILE_INPUTS, type TileSnapshot } from "@/lib/boards/indices-data";
import { loadIndexTiles } from "./index-tile-loader";

test("B5 both tile inputs share pending, visibility, isolated failure and cancellation", async () => {
  const saved = ["window", "document"].map(key => Object.getOwnPropertyDescriptor(globalThis, key));
  const timers = new Map<number, () => void>();
  const intervals: number[] = [];
  let visibility = "visible";
  let id = 0;
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    setInterval: (callback: () => void, ms: number) => { intervals.push(ms); timers.set(++id, callback); return id; },
    clearInterval: (key: number) => timers.delete(key),
  } });
  Object.defineProperty(globalThis, "document", { configurable: true, value: { get visibilityState() { return visibility; } } });
  const stops: (() => void)[] = [];
  try {
    for (const input of INDEX_TILE_INPUTS) {
      let calls = 0;
      let applied = 0;
      const pending: { resolve: (value: TileSnapshot) => void; reject: (error: Error) => void }[] = [];
      const stop = loadIndexTiles(input.definitions, input.refreshMs, async (_def, mode) => {
        assert.equal(mode, "prod"); calls++;
        return new Promise((resolve, reject) => pending.push({ resolve, reject }));
      }, "prod", (definitions, results) => {
        applied++;
        assert.equal(definitions, input.definitions);
        assert.deepEqual(results.map(result => result.status), ["fulfilled", "fulfilled", "rejected"]);
      });
      stops.push(stop);
      const tick = timers.get(id)!;
      tick();
      assert.equal(calls, 3, "pending refresh does not overlap");
      const snapshot: TileSnapshot = { price: 100, change: null, changePct: null, spark: [], points: [] };
      pending[0].resolve(snapshot); pending[1].resolve(snapshot); pending[2].reject(new Error("조회 실패"));
      await new Promise(resolve => setImmediate(resolve));
      assert.equal(applied, 1, "one failed tile does not discard other results");
      visibility = "hidden"; tick(); assert.equal(calls, 3);
      visibility = "visible"; tick(); assert.equal(calls, 6);
      stop();
      pending.slice(3).forEach(item => item.resolve(snapshot));
      await new Promise(resolve => setImmediate(resolve));
      assert.equal(applied, 1, "late response after mode cleanup is ignored");
    }
    assert.deepEqual(intervals, [15_000, 60_000]);
    assert.equal(timers.size, 0);
  } finally {
    stops.forEach(stop => stop());
    ["window", "document"].forEach((key, index) => {
      if (saved[index]) Object.defineProperty(globalThis, key, saved[index]!);
      else Reflect.deleteProperty(globalThis, key);
    });
  }
});
