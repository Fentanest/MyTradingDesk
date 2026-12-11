import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import ts from "typescript";
import { isReadOnlyDeskProduct, resolveConfirmedDeskProductType, resolveDiscoveredReadOnlyProductType } from "@/lib/desk-product";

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
    options: { readOnlyProduct: boolean; productType?: string; code?: string },
    calls: { runDomain: string[]; productInfo: unknown[][]; overlay: { stockInfo?: { productInfo?: unknown } } },
  ) => {
    const adapter = { fetchStockInfo: () => Promise.resolve({ overlay: {} }) };
    create(
      (effect: () => (() => void) | void) => { effect(); },
      true,
      options.readOnlyProduct,
      options.productType ?? "domestic_bond",
      options.code ?? "KR2033022D33",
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

test("ELW 57JBHH 조회 전용은 상품 정보 1건만 조회하고 주식 도메인·주문 경로를 열지 않는다", async () => {
  const run = stockInfoEffectHarness();
  const calls = { runDomain: [] as string[], productInfo: [] as unknown[][], overlay: {} as { stockInfo?: { productInfo?: unknown } } };
  run({ readOnlyProduct: true, productType: "elw", code: "57JBHH" }, calls);
  await flush();
  assert.deepEqual(calls.runDomain, []);
  assert.equal(calls.productInfo.length, 1);
  assert.equal(calls.productInfo[0]?.[1], "57JBHH");
  assert.equal((calls.productInfo[0]?.[2] as { productType?: string } | undefined)?.productType, "elw");
});

test("product_type 없는 직접 URL 의 product-info ELW 응답은 컨트롤러 상품군을 elw 로 전환한다", async () => {
  const controller = readFileSync(new URL("../useDeskController.ts", import.meta.url), "utf8");
  const start = controller.indexOf("  useEffect(() => {\n    const discovered = resolveDiscoveredReadOnlyProductType(");
  const endMarker = "overlay.stockInfo?.productInfo, selectedProductType]);";
  const end = controller.indexOf(endMarker, start) + endMarker.length;
  assert.ok(start >= 0 && end > start, "controller discovery effect slice must be found");
  const js = ts.transpile(controller.slice(start, end), { target: ts.ScriptTarget.ES2022 });
  const create = new Function("useEffect", "resolveDiscoveredReadOnlyProductType", "presentation", "selected", "overlay", "selectedProductType", "setSelectedProductType", js);
  const set: unknown[] = [];
  const mount = (selected: string, productInfo: unknown, current?: string) => create(
    (effect: () => void) => { effect(); }, resolveDiscoveredReadOnlyProductType,
    { id: "kr" }, selected, { stockInfo: { productInfo } }, current, (value: unknown) => set.push(value),
  );
  const elw = { market: "kr", symbol: "57JBHH", productType: "elw", orderSupported: false };
  mount("57JBHH", elw);
  assert.deepEqual(set, ["elw"]);
  // 이미 전환됐으면 다시 설정하지 않고, 이전 종목 응답은 새 종목을 바꾸지 않는다.
  mount("57JBHH", elw, "elw");
  mount("005930", elw);
  assert.deepEqual(set, ["elw"]);
  assert.equal(isReadOnlyDeskProduct("elw"), true);
});

test("모바일 셸은 조회 전용으로 확정되면 주식 탭을 정보 탭으로 맞추되 계좌 탭은 유지한다", () => {
  const shell = readFileSync(new URL("../mobile/DeskMobileShell.tsx", import.meta.url), "utf8");
  const file = ts.createSourceFile("DeskMobileShell.tsx", shell, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const effects: ts.ArrowFunction[] = [];
  const visit = (node: ts.Node) => {
    if (ts.isCallExpression(node) && node.expression.getText(file) === "useEffect" && ts.isArrowFunction(node.arguments[0])) effects.push(node.arguments[0]);
    ts.forEachChild(node, visit);
  };
  visit(file);
  const sync = effects.find(effect => effect.getText(file).includes("setActiveTab"));
  assert.ok(sync);
  // mobile-tab.test.tsx 는 마지막 effect 를 탭 매핑으로 추출하므로 동기화 effect 는 그보다 앞에 있어야 한다.
  assert.ok(effects.indexOf(sync) < effects.length - 1);
  const run = new Function("controller", "activeTab", "setActiveTab", `(${sync.getText(file)})();`) as (
    controller: { readOnlyProduct: boolean }, activeTab: string, setActiveTab: (tab: string) => void,
  ) => void;
  const next = (readOnlyProduct: boolean, activeTab: string) => {
    const tabs: string[] = [];
    run({ readOnlyProduct }, activeTab, tab => tabs.push(tab));
    return tabs;
  };
  assert.deepEqual(next(true, "orderbook"), ["info"]);
  assert.deepEqual(next(true, "chart"), ["info"]);
  assert.deepEqual(next(true, "info"), []);
  assert.deepEqual(next(true, "account"), []);
  assert.deepEqual(next(false, "orderbook"), []);
});

test("product_type 없는 직접 URL 진입 시 context 4패널을 기다리지 않고 ELW 판정을 즉시 반영한다", async () => {
  const start = source.indexOf("  useEffect(() => {\n    if (!ready || readOnlyProduct || productType) {");
  const endMarker = "}, [ready, readOnlyProduct, productType, market, code, productProbeRetry]);";
  const end = source.indexOf(endMarker, start) + endMarker.length;
  assert.ok(start >= 0 && end > start, "fast read-only discovery probe effect must be found");
  const js = ts.transpile(source.slice(start, end), { target: ts.ScriptTarget.ES2022 });
  const create = new Function(
    "useEffect", "ready", "readOnlyProduct", "productType", "market", "code", "productProbeRetry",
    "getDeskProductInfo", "resolveConfirmedDeskProductType", "setOverlay", "setProductProbeError", "errorMessage", js,
  );
  const runProbe = async (
    opts: { readOnlyProduct: boolean; productType?: string; code: string },
    response: unknown,
  ) => {
    let calls = 0;
    let overlay: { stockInfo?: { productInfo?: unknown } } = {};
    let probeError: string | null = null;
    create(
      (effect: () => (() => void) | void) => { effect(); },
      true, opts.readOnlyProduct, opts.productType, "kr", opts.code, 0,
      async () => { calls += 1; return response; },
      resolveConfirmedDeskProductType,
      (updater: (prev: typeof overlay) => typeof overlay) => { overlay = updater(overlay); },
      (next: string | null) => { probeError = next; },
      (error: unknown, fallback: string) => (error instanceof Error ? error.message : fallback),
    );
    await flush();
    return { calls, overlay, probeError };
  };
  const elw = { market: "kr", symbol: "57JBHH", productType: "elw", orderSupported: false };
  const discovered = await runProbe({ readOnlyProduct: false, code: "57JBHH" }, elw);
  assert.equal(discovered.calls, 1);
  assert.deepEqual(discovered.overlay.stockInfo?.productInfo, elw);
  // 일반 주식·ETF 도 일치하는 응답이면 overlay 에 반영해 주문 패널 잠금을 즉시 푼다.
  const stockInfo = { market: "kr", symbol: "005930", productType: "stock", orderSupported: true };
  const stock = await runProbe({ readOnlyProduct: false, code: "005930" }, stockInfo);
  assert.equal(stock.calls, 1);
  assert.deepEqual(stock.overlay.stockInfo?.productInfo, stockInfo);
  // 현재 종목과 다른 응답(늦게 도착한 이전 종목)은 반영하지 않는다.
  // 잠금은 풀지 않고(overlay 미반영) 확인 실패로 드러낸다.
  const stale = await runProbe({ readOnlyProduct: false, code: "000660" }, stockInfo);
  assert.equal(stale.overlay.stockInfo, undefined);
  assert.equal(stale.probeError, "상품군을 확인하지 못했습니다");
  const explicit = await runProbe({ readOnlyProduct: false, productType: "stock", code: "005930" }, elw);
  assert.equal(explicit.calls, 0);
});

test("상품 판정 프로브 실패는 잠금을 풀지 않고 productProbeError 로 드러내며 재시도 성공 시 초기화된다", async () => {
  const start = source.indexOf("  useEffect(() => {\n    if (!ready || readOnlyProduct || productType) {");
  const endMarker = "}, [ready, readOnlyProduct, productType, market, code, productProbeRetry]);";
  const end = source.indexOf(endMarker, start) + endMarker.length;
  assert.ok(start >= 0 && end > start, "product probe effect must be found");
  const js = ts.transpile(source.slice(start, end), { target: ts.ScriptTarget.ES2022 });
  const create = new Function(
    "useEffect", "ready", "readOnlyProduct", "productType", "market", "code", "productProbeRetry",
    "getDeskProductInfo", "resolveConfirmedDeskProductType", "setOverlay", "setProductProbeError", "errorMessage", js,
  );
  let overlay: { stockInfo?: { productInfo?: unknown } } = {};
  let probeError: string | null = null;
  let attempt = 0;
  const stock = { market: "kr", symbol: "005930", productType: "stock", orderSupported: true };
  const run = async (retry: number) => {
    create(
      (effect: () => (() => void) | void) => { effect(); },
      true, false, undefined, "kr", "005930", retry,
      async () => { attempt += 1; if (attempt === 1) throw new Error("gateway down"); return stock; },
      resolveConfirmedDeskProductType,
      (updater: (prev: typeof overlay) => typeof overlay) => { overlay = updater(overlay); },
      (next: string | null) => { probeError = next; },
      (error: unknown, fallback: string) => (error instanceof Error ? error.message : fallback),
    );
    await flush();
  };
  await run(0);
  const read = () => ({ error: probeError as string | null, stockInfo: overlay.stockInfo as { productInfo?: unknown } | undefined });
  assert.equal(read().error, "gateway down");
  assert.equal(read().stockInfo, undefined, "실패해도 productInfo 를 만들어 잠금을 풀지 않는다");
  await run(1);
  assert.equal(read().error, null);
  assert.deepEqual(read().stockInfo?.productInfo, stock);
});

test("미장 product-info 의 overseas_fo 응답도 컨트롤러 상품군을 조회 전용으로 전환한다", () => {
  const controller = readFileSync(new URL("../useDeskController.ts", import.meta.url), "utf8");
  const start = controller.indexOf("  useEffect(() => {\n    const discovered = resolveDiscoveredReadOnlyProductType(");
  const endMarker = "overlay.stockInfo?.productInfo, selectedProductType]);";
  const end = controller.indexOf(endMarker, start) + endMarker.length;
  assert.ok(start >= 0 && end > start, "controller discovery effect slice must be found");
  const js = ts.transpile(controller.slice(start, end), { target: ts.ScriptTarget.ES2022 });
  const create = new Function("useEffect", "resolveDiscoveredReadOnlyProductType", "presentation", "selected", "overlay", "selectedProductType", "setSelectedProductType", js);
  const set: unknown[] = [];
  create((effect: () => void) => { effect(); }, resolveDiscoveredReadOnlyProductType,
    { id: "us" }, "NQZ26", { stockInfo: { productInfo: { market: "us", symbol: "NQZ26", productType: "overseas_fo", orderSupported: false } } }, undefined,
    (value: unknown) => set.push(value));
  assert.deepEqual(set, ["overseas_fo"]);
});
