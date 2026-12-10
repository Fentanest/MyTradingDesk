import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import ts from "typescript";

const source = readFileSync(new URL("./useDeskLiveData.ts", import.meta.url), "utf8");
const flush = () => new Promise<void>(resolve => setImmediate(resolve));

function stockInfoEffectHarness() {
  const start = source.indexOf('  useEffect(() => {\n    if (!ready) return;\n    if (!readOnlyProduct) return runDomain("stockInfo"');
  const endMarker = "}, [ready, readOnlyProduct, productType, code, market, adapter, runDomain, stockInfoRetry]);";
  const end = source.indexOf(endMarker, start) + endMarker.length;
  assert.ok(start >= 0 && end > start, "stockInfo effect slice must be found");
  const js = ts.transpile(source.slice(start, end), { target: ts.ScriptTarget.ES2022 });
  const create = new Function(
    "useEffect", "ready", "readOnlyProduct", "productType", "code", "market", "adapter",
    "runDomain", "stockInfoRetry", "setStatus", "setOverlay", "getDeskProductInfo",
    "nowTimeLabel", "errorMessage", js,
  );
  return (
    options: { readOnlyProduct: boolean },
    calls: { runDomain: string[]; productInfo: unknown[][]; overlay: { stockInfo?: { productInfo?: unknown } } },
  ) => {
    const adapter = { fetchStockInfo: () => Promise.resolve({ overlay: {} }) };
    create(
      (effect: () => (() => void) | void) => { effect(); },
      true,
      options.readOnlyProduct,
      "domestic_bond",
      "KR2033022D33",
      "kr",
      adapter,
      (domain: string, fetcher: unknown) => { calls.runDomain.push(domain); void fetcher; return () => {}; },
      0,
      () => {},
      (updater: (prev: typeof calls.overlay) => typeof calls.overlay) => {
        calls.overlay = updater(calls.overlay);
      },
      async (...args: unknown[]) => { calls.productInfo.push(args); return { productType: "domestic_bond", name: "국고채" }; },
      () => "00:00:00",
      (error: unknown) => String(error),
    );
  };
}

test("조회 전용 상품 정보는 context-service 4패널 대신 상품 정보 단독 1건만 조회한다", async () => {
  const run = stockInfoEffectHarness();
  const calls = { runDomain: [] as string[], productInfo: [] as unknown[][], overlay: {} as { stockInfo?: { productInfo?: unknown } } };
  run({ readOnlyProduct: true }, calls);
  await flush();
  assert.deepEqual(calls.runDomain, []);
  assert.equal(calls.productInfo.length, 1);
  assert.equal(calls.productInfo[0]?.[0], "kr");
  assert.equal(calls.productInfo[0]?.[1], "KR2033022D33");
  assert.equal((calls.productInfo[0]?.[2] as { productType?: string } | undefined)?.productType, "domestic_bond");
  assert.equal((calls.overlay.stockInfo?.productInfo as { name?: string } | undefined)?.name, "국고채");
});

test("일반 상품 정보 도메인은 기존 context-service 패널 경로를 유지한다", async () => {
  const run = stockInfoEffectHarness();
  const calls = { runDomain: [] as string[], productInfo: [] as unknown[][], overlay: {} as { stockInfo?: { productInfo?: unknown } } };
  run({ readOnlyProduct: false }, calls);
  await flush();
  assert.deepEqual(calls.runDomain, ["stockInfo"]);
  assert.deepEqual(calls.productInfo, []);
});

test("조회 전용 잠금은 equityReady·selectedCode·빈 뉴스/보고서·비대기 상태로 배선된다", () => {
  assert.match(source, /const equityReady = ready && !readOnlyProduct;/);
  assert.match(source, /readOnlyProduct \? "" : adapter\.normalizeCode \? adapter\.normalizeCode\(code\) : code/);
  assert.match(source, /readOnlyProduct \? \{ news: \[\], agentReports: \[\], financials: undefined \} : \{\}/);
  assert.match(source, /news: \{ origin: "sample", empty: true \}/);
  assert.match(source, /agents: \{ origin: "sample", empty: true \}/);
  assert.match(source, /financials: \{ origin: "sample", empty: true \}/);
  // 종목별 주식 도메인 effect 가 모두 equityReady 로 막힌다.
  assert.ok((source.match(/if \(!equityReady\) return;/g) ?? []).length >= 8);
});
