import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { deskDomainTimeoutMs, US_CHART_HTTP_TIMEOUT_MS, waitForDeskRequest, withDeskRequestTimeout } from "./request-timeout";

test("타임아웃 reject 뒤 runDomain 형태의 inFlight 잠금이 해제된다", async () => {
  let inFlight = false;
  let calls = 0;
  let timedOutSignal: AbortSignal | undefined;
  const run = async (hang: boolean) => {
    if (inFlight) return;
    inFlight = true;
    try {
      calls += 1;
      await withDeskRequestTimeout(
        undefined,
        async (signal) => {
          if (hang) {
            timedOutSignal = signal;
            return await new Promise<never>(() => undefined);
          }
          return "ok";
        },
        5,
      );
    } finally {
      // useDeskLiveData.runDomain과 같은 해제 계약. settle되지 않던 요청도 이제 도달한다.
      inFlight = false;
    }
  };

  await assert.rejects(run(true), { name: "TimeoutError" });
  assert.equal(timedOutSignal?.aborted, true);
  assert.equal(inFlight, false);
  await run(false);
  assert.equal(calls, 2);
  assert.equal(inFlight, false);
});

test("abort된 소비자는 공유 요청의 늦은 결과로 상태를 오염시키지 않는다", async () => {
  const controller = new AbortController();
  let resolveRequest!: (value: string) => void;
  const shared = new Promise<string>((resolve) => {
    resolveRequest = resolve;
  });
  let state = "initial";
  const consumer = (async () => {
    try {
      const value = await waitForDeskRequest(shared, controller.signal);
      state = value;
    } catch (error) {
      assert.equal((error as Error).name, "AbortError");
    }
  })();

  controller.abort();
  resolveRequest("stale");
  await consumer;
  assert.equal(state, "initial");
  assert.equal(await shared, "stale");
});

test("LIVE2-F1 all US daily consumers wait past the gateway without early failure", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  for (const domain of ["candles", "intraday", "technical"]) {
    assert.equal(deskDomainTimeoutMs("us", domain), US_CHART_HTTP_TIMEOUT_MS);
    assert.ok(deskDomainTimeoutMs("us", domain) > 35_000);
  }
  assert.equal(deskDomainTimeoutMs("kr", "candles"), US_CHART_HTTP_TIMEOUT_MS);
  assert.equal(deskDomainTimeoutMs("kr", "stockInfo"), 60_000);
  assert.equal(deskDomainTimeoutMs("us", "quote"), 20_000);
  let resolve!: (value: string) => void;
  const request = withDeskRequestTimeout(undefined, () => new Promise<string>(r => { resolve = r; }), deskDomainTimeoutMs("us", "candles"));
  t.mock.timers.tick(32_000);
  resolve("first-entry success");
  assert.equal(await request, "first-entry success");
  t.mock.timers.reset();
});
