import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import test from "node:test";

import {
  PRICING_REVISION_EVENT_NAME,
  PRICING_REVISION_STORAGE_KEY,
  publishPricingRevision,
  subscribePricingRevision,
} from "./pricing-revision-sync";
import { PortfolioRevaluationScheduler, portfolioRevaluationIdentity } from "./portfolio-revaluation-scheduler";

function fakeWindow(storageThrows = false) {
  const events = new EventTarget();
  const writes: Array<[string, string]> = [];
  return {
    target: {
      addEventListener: events.addEventListener.bind(events),
      removeEventListener: events.removeEventListener.bind(events),
      dispatchEvent: events.dispatchEvent.bind(events),
      localStorage: {
        setItem(key: string, value: string) {
          if (storageThrows) throw new Error("storage disabled");
          writes.push([key, value]);
        },
      },
    } as unknown as Window,
    events,
    writes,
  };
}

test("설정 저장 revision은 storage와 같은 문서 구독자에 각각 한 번 전달된다", () => {
  const fake = fakeWindow();
  const received: string[] = [];
  const unsubscribe = subscribePricingRevision((revision) => received.push(revision), fake.target);
  publishPricingRevision(" pricing-new ", fake.target);
  unsubscribe();
  assert.deepEqual(fake.writes, [[PRICING_REVISION_STORAGE_KEY, "pricing-new"]]);
  assert.deepEqual(received, ["pricing-new"]);
});

test("storage 저장 실패도 서버 저장 성공 통지를 막지 않는다", () => {
  const fake = fakeWindow(true);
  const received: string[] = [];
  const unsubscribe = subscribePricingRevision((revision) => received.push(revision), fake.target);
  publishPricingRevision("pricing-new", fake.target);
  unsubscribe();
  assert.deepEqual(received, ["pricing-new"]);
});

test("다른 탭 storage 통지는 구독되고 해제 뒤에는 무시된다", () => {
  const fake = fakeWindow();
  const received: string[] = [];
  const unsubscribe = subscribePricingRevision((revision) => received.push(revision), fake.target);
  const event = new Event("storage") as Event & { key: string; newValue: string };
  event.key = PRICING_REVISION_STORAGE_KEY;
  event.newValue = "pricing-other-tab";
  fake.events.dispatchEvent(event);
  unsubscribe();
  fake.events.dispatchEvent(new CustomEvent(PRICING_REVISION_EVENT_NAME, { detail: { revision: "ignored" } }));
  assert.deepEqual(received, ["pricing-other-tab"]);
});

test("설정 저장 통지 sequence는 batch 응답 revision과 무관하게 요청을 한 번만 추가한다", async () => {
  const fake = fakeWindow();
  const scheduler = new PortfolioRevaluationScheduler<string>();
  const flush = async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await Promise.resolve();
  };
  let calls = 0;
  const execute = async () => ({ value: `v${++calls}`, identity: `server-${calls}`, nextRevaluationAt: null });
  scheduler.configure("pricing-old", execute, () => {}, () => {});
  await flush();
  assert.equal(calls, 1);

  let sequence = 0;
  const unsubscribe = subscribePricingRevision(() => {
    scheduler.configure(`change-${++sequence}`, execute, () => {}, () => {});
  }, fake.target);
  publishPricingRevision("pricing-new", fake.target);
  await flush();
  assert.equal(calls, 2);
  publishPricingRevision("same-account-revision", fake.target);
  await flush();
  assert.equal(calls, 3);
  assert.equal(sequence, 2);
  unsubscribe();
  scheduler.dispose();
});

test("publisher 통지와 batch hash 응답은 저장당 한 요청만 만들고 마지막 집계를 채택한다", async () => {
  const fake = fakeWindow();
  const scheduler = new PortfolioRevaluationScheduler<string>();
  const hashBatch = (accountRevision: string) =>
    createHash("sha256").update(JSON.stringify({ "acct-1": accountRevision })).digest("hex");
  const flush = async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await Promise.resolve();
  };
  let sequence = 0;
  let calls = 0;
  let batchRevision = hashBatch("account-initial");
  let serverBatchRevision = batchRevision;
  const configure = () => {
    const request = { accounts: [{ account_ref: "acct-1", prices: [] }], pricing_revision_seen: batchRevision };
    scheduler.configure(
      portfolioRevaluationIdentity({
        request,
        holdingGeneration: "holding-1",
        valuationGeneration: "valuation-1",
        pricingChangeSequence: sequence,
        afterCostEnabled: false,
        quoteRevision: [],
      }),
      async () => ({ value: serverBatchRevision, identity: `server-${++calls}`, nextRevaluationAt: null }),
      (response) => {
        batchRevision = response;
        configure();
      },
      () => {},
    );
  };
  configure();
  await flush();
  assert.equal(calls, 1);

  const unsubscribe = subscribePricingRevision(() => {
    sequence += 1;
    configure();
  }, fake.target);
  serverBatchRevision = hashBatch("account-save-1");
  publishPricingRevision("account-save-1", fake.target);
  await flush();
  assert.equal(calls, 2);
  assert.equal(batchRevision, serverBatchRevision);

  serverBatchRevision = hashBatch("account-save-2");
  publishPricingRevision("account-save-2", fake.target);
  await flush();
  assert.equal(calls, 3);
  assert.equal(batchRevision, hashBatch("account-save-2"));
  unsubscribe();
  scheduler.dispose();
});

test("연속 저장 2회는 최대 2회 요청하고 늦은 첫 batch 응답을 폐기한다", async () => {
  const fake = fakeWindow();
  const scheduler = new PortfolioRevaluationScheduler<string>();
  const pending = new Map<string, (value: { value: string; identity: string; nextRevaluationAt: null }) => void>();
  const accepted: string[] = [];
  let sequence = 0;
  let calls = 0;
  let serverRevision = "batch-initial";
  const flush = async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await Promise.resolve();
  };
  const configure = () => {
    const revision = serverRevision;
    scheduler.configure(
      portfolioRevaluationIdentity({
        request: { accounts: [{ account_ref: "acct-1" }], pricing_revision_seen: accepted.at(-1) ?? "" },
        holdingGeneration: "holding-1",
        valuationGeneration: "valuation-1",
        pricingChangeSequence: sequence,
        afterCostEnabled: false,
        quoteRevision: [],
      }),
      async () => {
        calls += 1;
        if (revision === "batch-initial") return { value: revision, identity: revision, nextRevaluationAt: null };
        return new Promise((resolve) => pending.set(revision, resolve));
      },
      (response) => accepted.push(response),
      () => {},
    );
  };
  configure();
  await flush();

  const unsubscribe = subscribePricingRevision(() => {
    sequence += 1;
    configure();
  }, fake.target);
  serverRevision = "batch-save-1";
  publishPricingRevision("account-save-1", fake.target);
  await flush();
  serverRevision = "batch-save-2";
  publishPricingRevision("account-save-2", fake.target);
  await flush();
  assert.equal(calls, 2); // initial + one running save; the latest save waits.
  assert.deepEqual(accepted, ["batch-initial"]);
  pending.get("batch-save-1")?.({ value: "batch-save-1", identity: "server-1", nextRevaluationAt: null });
  await flush();
  await flush();
  assert.equal(calls, 3);
  pending.get("batch-save-2")?.({ value: "batch-save-2", identity: "server-2", nextRevaluationAt: null });
  await flush();
  assert.deepEqual(accepted, ["batch-initial", "batch-save-2"]);
  unsubscribe();
  scheduler.dispose();
});
