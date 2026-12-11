import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import test from "node:test";
import type { ComponentProps, MemoExoticComponent, ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskWatchlistSidebar } from "./DeskPanels";
import { DeskOrderActivityPanel } from "./DeskFeaturePanels";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";
import type { DeskOrder } from "./types";

const react = createRequire(import.meta.url)("react") as typeof import("react");
type SidebarProps = ComponentProps<typeof DeskWatchlistSidebar>;
const { type: Sidebar } = DeskWatchlistSidebar as MemoExoticComponent<(props: SidebarProps) => ReactElement>;

test("desk search shows unconfirmed and partial results while preserving the complete empty message", async (t) => {
  const warning = "거래소 미확인 1건 — 티커로 검색하면 거래소를 확인합니다";
  const net = { symbol: "NET", name: "클라우드플레어", exchange: "" };
  let response: { items: typeof net[]; partial: boolean; warning?: string; stale?: boolean; master_fetched_at?: string } = {
    items: [net], partial: true, warning,
  };
  const requests: [string | null, string | null][] = [];
  t.mock.method(globalThis, "fetch", async (input: RequestInfo | URL) => {
    const url = new URL(String(input));
    if (url.pathname === "/api/symbols/status") {
      return Response.json({ total_count: 100, needs_update: false });
    }
    requests.push([url.searchParams.get("market"), url.searchParams.get("q")]);
    return Response.json(response);
  });
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const windowDescriptor = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    location: new URL("http://localhost:3000/markets"),
    localStorage: { getItem: () => null },
    setTimeout,
    clearTimeout,
  } });
  t.after(() => {
    if (windowDescriptor) Object.defineProperty(globalThis, "window", windowDescriptor);
    else Reflect.deleteProperty(globalThis, "window");
  });

  // Run the sidebar's real search effect against a mocked API without a DOM.
  const states: unknown[] = [];
  const effects: (() => void | (() => void))[] = [];
  let cursor = 0;
  t.mock.method(react, "useState", (initial: unknown) => {
    const slot = cursor++;
    if (!(slot in states)) states[slot] = initial;
    return [states[slot], (value: unknown) => { states[slot] = value; }];
  });
  t.mock.method(react, "useEffect", (effect: () => void | (() => void)) => { effects.push(effect); });
  t.mock.method(react, "useMemo", (compute: () => unknown) => compute());
  t.mock.method(react, "useRef", (initial: unknown) => ({ current: initial }));
  const props: SidebarProps = {
    presentation: US_PRESENTATION,
    items: [{ code: "AAPL", name: "Apple", exchange: "NAS", price: null, rate: null }],
    selected: "AAPL", filterVisible: true, filter: "클라우드플레어", onSelect() {},
  };
  const render = () => {
    cursor = 0;
    effects.length = 0;
    return renderToStaticMarkup(Sidebar(props));
  };
  let cleanup: void | (() => void);
  const advance = async (ms: number) => {
    t.mock.timers.tick(ms);
    await new Promise<void>(resolve => setImmediate(resolve));
  };
  const search = async () => {
    cleanup?.();
    render();
    cleanup = effects[0]();
    await advance(250);
  };
  const empty = /일치하는 종목이 없습니다/;
  const unconfirmed = new RegExp(warning);

  await search();
  assert.deepEqual(requests, [["us", "클라우드플레어"]]);
  const first = render();
  assert.match(first, unconfirmed);
  assert.doesNotMatch(first, empty);
  await advance(1_500);
  assert.deepEqual(requests, [["us", "클라우드플레어"], ["us", "클라우드플레어"]]);
  const retried = render();
  assert.match(retried, unconfirmed);
  assert.doesNotMatch(retried, empty);

  props.filter = "클라우드";
  assert.doesNotMatch(render(), unconfirmed);
  response = { items: [{ ...net, exchange: "NYS" }], partial: true };
  await search();
  const partial = render();
  assert.match(partial, /data-desk-search-result="NET"/);
  assert.match(partial, /일부 결과만 표시/);
  assert.doesNotMatch(partial, unconfirmed);
  assert.doesNotMatch(partial, empty);

  props.presentation = KR_PRESENTATION;
  assert.doesNotMatch(render(), /일부 결과만 표시|data-desk-search-result="NET"/);
  response = { items: [], partial: false };
  await search();
  assert.deepEqual(requests.at(-1), [null, "클라우드"]);
  const complete = render();
  assert.match(complete, empty);
  assert.doesNotMatch(complete, /미확인|일부 결과만 표시/);
  props.items = [{ code: "005930", name: "삼성전자", exchange: "kospi", price: null, rate: null }];
  props.filter = "일치하지 않는 이름";
  response = { items: [], partial: false, stale: true, master_fetched_at: "2026-10-20T15:02:00Z" };
  await search();
  const staleEmpty = render();
  assert.match(staleEmpty, /이전 목록 · 기준 2026-10-21 00:02/);
  assert.match(staleEmpty, empty);

  props.filter = "";
  assert.doesNotMatch(render(), empty);
  await search();
});

test("관심 종목 줄은 지난 세션 종가에도 거래일을 표시한다", () => {
  const us = renderToStaticMarkup(react.createElement(Sidebar, {
    presentation: US_PRESENTATION, selected: "AAPL", onSelect() {},
    items: [{ code: "AAPL", name: "Apple", exchange: "NAS", price: 345.87, rate: -0.28, quoteLabel: "정규장 종가 · 2026-12-04" }],
  }));
  // 미장 종가는 실제 체결 시각 증거가 없어 날짜만 표기한다 — 그래도 날짜는 빠지지 않는다.
  assert.match(us, /정규장 종가 · 2026-12-04/);
  const kr = renderToStaticMarkup(react.createElement(Sidebar, {
    presentation: KR_PRESENTATION, selected: "005930", onSelect() {},
    items: [{ code: "005930", name: "삼성전자", exchange: "kospi", price: 190900, rate: -5.02, quoteLabel: "마지막 체결 · 2026. 12. 04. 19:59:59 KST" }],
  }));
  assert.match(kr, /마지막 체결 · 2026\. 12\. 04\. 19:59:59 KST/);
});

test("관심 종목 줄은 공용 보조 관측을 종가 옆에 덧붙이고, 값이 없으면 - 로 끝난다", () => {
  const us = renderToStaticMarkup(react.createElement(Sidebar, {
    presentation: US_PRESENTATION, selected: "AAPL", onSelect() {},
    items: [
      { code: "AAPL", name: "Apple", exchange: "NAS", price: 345.87, rate: -0.28,
        quoteLabel: "정규장 종가 · 2026-12-04", secondaryQuoteLabel: "애프터 마지막 243.12 · 12-04 19:59:58 ET" },
      { code: "NVDA", name: "NVIDIA", exchange: "NAS", price: 182.4, rate: 1.1,
        quoteLabel: "정규장 종가 · 2026-12-04", secondaryQuoteLabel: "애프터 마지막 · -" },
    ],
  }));
  assert.match(us, /정규장 종가 · 2026-12-04<span data-desk-secondary-quote="true"> \/ 애프터 마지막 243.12 · 12-04 19:59:58 ET<\/span>/);
  assert.match(us, /정규장 종가 · 2026-12-04<span data-desk-secondary-quote="true"> \/ 애프터 마지막 · -<\/span>/);
  // 국장은 입력이 없으므로 기존 줄 그대로다(보조 줄 미생성).
  const kr = renderToStaticMarkup(react.createElement(Sidebar, {
    presentation: KR_PRESENTATION, selected: "005930", onSelect() {},
    items: [{ code: "005930", name: "삼성전자", exchange: "kospi", price: 190900, rate: -5.02,
      quoteLabel: "마지막 체결 · 2026. 12. 04. 19:59:59 KST" }],
  }));
  assert.doesNotMatch(kr, /data-desk-secondary-quote/);
  assert.match(kr, /마지막 체결 · 2026\. 12\. 04\. 19:59:59 KST/);
});

type OrderActivityProps = ComponentProps<typeof DeskOrderActivityPanel>;
const { type: OrderActivity } = DeskOrderActivityPanel as MemoExoticComponent<(props: OrderActivityProps) => ReactElement>;

function collectNodes(node: unknown): ReactElement<Record<string, unknown>>[] {
  if (!node || typeof node !== "object") return [];
  if (Array.isArray(node)) return node.flatMap(collectNodes);
  const el = node as ReactElement<Record<string, unknown>>;
  return [el, ...collectNodes(el.props?.children)];
}

test("D519: DeskOrderActivityPanel defaults to account-wide and toggles '이 종목만' across both KR and US desks", (t) => {
  for (const tc of [
    {
      name: "us",
      presentation: US_PRESENTATION,
      selectedCode: " aapl ",
      emptySelectedCode: "NVDA",
      orders: [
        { time: "10:02:00", code: "AAPL", side: "매수", priceType: "지정가", price: 230, qty: 3, openQty: 2, status: "부분체결", orderNo: "u1", fromPending: true },
        { time: "10:01:00", code: "MSFT", side: "매도", priceType: "지정가", price: 420, qty: 5, openQty: 5, status: "접수", orderNo: "u2", fromPending: true },
        { time: "09:31:00", code: "MSFT", side: "매수", priceType: "지정가", price: 418, qty: 1, openQty: 0, status: "체결", orderNo: "u3" },
      ] as DeskOrder[],
      included: "AAPL",
      excluded: "MSFT",
    },
    {
      name: "kr",
      presentation: KR_PRESENTATION,
      selectedCode: " A005930 ",
      emptySelectedCode: "035420",
      orders: [
        { time: "10:02:00", code: "005930", side: "매수", priceType: "지정가", price: 70000, qty: 3, openQty: 2, status: "부분체결", orderNo: "k1", fromPending: true },
        { time: "10:01:00", code: "A000660", side: "매도", priceType: "지정가", price: 200000, qty: 5, openQty: 5, status: "접수", orderNo: "k2", fromPending: true },
        { time: "09:31:00", code: "000660", side: "매수", priceType: "지정가", price: 199000, qty: 1, openQty: 0, status: "체결", orderNo: "k3" },
      ] as DeskOrder[],
      included: "005930",
      excluded: "000660",
    },
  ]) {
    const states: unknown[] = [];
    let cursor = 0;
    const stateMock = t.mock.method(react, "useState", (initial: unknown) => {
      const slot = cursor++;
      if (!(slot in states)) states[slot] = initial;
      return [states[slot], (value: unknown) => { states[slot] = value; }];
    });
    const props: OrderActivityProps = {
      presentation: tc.presentation,
      selectedCode: tc.selectedCode,
      orders: tc.orders,
      meta: { syncedAt: "10:02:00 동기화", authRequired: false, syncing: false },
      status: { phase: "live" },
      historyStatus: { phase: "live" },
    };
    const renderTree = () => { cursor = 0; return OrderActivity(props); };
    const renderHtml = () => renderToStaticMarkup(renderTree());
    const findButton = (label: string) => collectNodes(renderTree()).find((n) => n.type === "button" && n.props.children === label);

    // 1. Default scope is 계좌 전체: both open and history show all symbols + 종목 column.
    const allHtml = renderHtml();
    assert.match(allHtml, /<th>종목<\/th>/, tc.name);
    assert.match(allHtml, new RegExp(tc.included), tc.name);
    assert.match(allHtml, new RegExp(tc.excluded), tc.name);
    assert.match(allHtml.split("최근 주문/체결 내역")[0], /2건/, tc.name);
    assert.match(allHtml.split("최근 주문/체결 내역")[1], /3건/, tc.name);
    assert.equal(findButton("계좌 전체")?.props["aria-pressed"], true, tc.name);
    assert.equal(findButton("이 종목만")?.props["aria-pressed"], false, tc.name);

    // 2. Toggle to '이 종목만': both pending and history filter to selectedCode.
    (findButton("이 종목만")?.props.onClick as () => void)();
    const symbolHtml = renderHtml();
    assert.match(symbolHtml, new RegExp(tc.included), tc.name);
    assert.doesNotMatch(symbolHtml, new RegExp(tc.excluded), tc.name);
    assert.match(symbolHtml.split("최근 주문/체결 내역")[0], /1건/, tc.name);
    assert.match(symbolHtml.split("최근 주문/체결 내역")[1], /1건/, tc.name);

    // 3. Symbol with 0 matching orders shows honest empty states on both cards.
    props.selectedCode = tc.emptySelectedCode;
    const emptySymbolHtml = renderHtml();
    assert.match(emptySymbolHtml, /선택 종목의 미체결 주문이 없습니다\./, tc.name);
    assert.match(emptySymbolHtml, /선택 종목의 주문\/체결 내역이 없습니다\./, tc.name);
    assert.match(emptySymbolHtml.split("최근 주문/체결 내역")[0], /0건/, tc.name);
    assert.match(emptySymbolHtml.split("최근 주문/체결 내역")[1], /0건/, tc.name);

    // 4. Toggle back to '계좌 전체' restores all rows.
    props.selectedCode = tc.selectedCode;
    (findButton("계좌 전체")?.props.onClick as () => void)();
    const restoredHtml = renderHtml();
    assert.match(restoredHtml, new RegExp(tc.included), tc.name);
    assert.match(restoredHtml, new RegExp(tc.excluded), tc.name);
    assert.match(restoredHtml.split("최근 주문/체결 내역")[1], /3건/, tc.name);

    // 5. Missing selectedCode disables '이 종목만' and keeps account-wide rows.
    props.selectedCode = "";
    assert.equal(findButton("이 종목만")?.props.disabled, true, tc.name);
    assert.match(renderHtml(), new RegExp(tc.excluded), tc.name);

    stateMock.mock.restore();
  }

  // US single-letter ticker "A" must not have leading A stripped like KR codes.
  const states: unknown[] = [];
  let cursor = 0;
  const stateMock = t.mock.method(react, "useState", (initial: unknown) => {
    const slot = cursor++;
    if (!(slot in states)) states[slot] = initial;
    return [states[slot], (value: unknown) => { states[slot] = value; }];
  });
  const props: OrderActivityProps = {
    presentation: US_PRESENTATION,
    selectedCode: "A",
    orders: [
      { time: "10:00:00", code: "A", side: "매수", priceType: "지정가", price: 130, qty: 1, openQty: 1, status: "접수", orderNo: "a1", fromPending: true },
      { time: "10:01:00", code: "AAPL", side: "매수", priceType: "지정가", price: 230, qty: 1, openQty: 1, status: "접수", orderNo: "a2", fromPending: true },
    ],
    meta: { syncedAt: "10:01:00 동기화", authRequired: false, syncing: false },
    status: { phase: "live" },
    historyStatus: { phase: "live" },
  };
  const renderTree = () => { cursor = 0; return OrderActivity(props); };
  const btn = collectNodes(renderTree()).find((n) => n.type === "button" && n.props.children === "이 종목만");
  (btn?.props.onClick as () => void)();
  cursor = 0;
  const html = renderToStaticMarkup(OrderActivity(props));
  assert.match(html, />A<\/td>/);
  assert.doesNotMatch(html, /AAPL/);
  stateMock.mock.restore();
});

test("국장 검색에만 ELW 칩이 있고 선택하면 elw 필터로 검색해 ELW 배지를 보여준다", async (t) => {
  const requests: URL[] = [];
  t.mock.method(globalThis, "fetch", async (input: RequestInfo | URL) => {
    const url = new URL(String(input), "http://localhost:3000");
    if (url.pathname === "/api/symbols/status") return Response.json({ total_count: 100, needs_update: false });
    requests.push(url);
    return Response.json({
      partial: false,
      items: [{ code: "57JBHH", name: "삼성전자 콜 ELW", exchange: "elw", product_type: "elw", product_label: "ELW" }],
    });
  });
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const windowDescriptor = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    location: new URL("http://localhost:3000/markets"),
    localStorage: { getItem: () => null },
    setTimeout,
    clearTimeout,
  } });
  t.after(() => {
    if (windowDescriptor) Object.defineProperty(globalThis, "window", windowDescriptor);
    else Reflect.deleteProperty(globalThis, "window");
  });
  const states: unknown[] = [];
  const effects: (() => void | (() => void))[] = [];
  let cursor = 0;
  t.mock.method(react, "useState", (initial: unknown) => {
    const slot = cursor++;
    if (!(slot in states)) states[slot] = initial;
    return [states[slot], (value: unknown) => { states[slot] = value; }];
  });
  t.mock.method(react, "useEffect", (effect: () => void | (() => void)) => { effects.push(effect); });
  t.mock.method(react, "useMemo", (compute: () => unknown) => compute());
  t.mock.method(react, "useRef", (initial: unknown) => ({ current: initial }));
  const props: SidebarProps = {
    presentation: KR_PRESENTATION,
    items: [{ code: "005930", name: "삼성전자", exchange: "kospi", price: null, rate: null }],
    selected: "005930", filterVisible: true, filter: "57JBHH", onSelect() {},
  };
  const render = () => {
    cursor = 0;
    effects.length = 0;
    return renderToStaticMarkup(Sidebar(props));
  };

  const kr = render();
  assert.match(kr, /data-desk-product-filter="elw"[^>]*>ELW</);
  props.presentation = US_PRESENTATION;
  assert.doesNotMatch(render(), /data-desk-product-filter="elw"/);

  props.presentation = KR_PRESENTATION;
  render();
  // ELW 칩 선택 = 상품군 필터 상태를 elw 로 바꾼 것과 같다.
  const filterSlot = states.findIndex(value => (value as { value?: string } | null)?.value === "all");
  assert.ok(filterSlot >= 0);
  states[filterSlot] = { market: "kr", value: "elw" };
  const pressed = render();
  assert.match(pressed, /aria-pressed="true"[^>]*data-desk-product-filter="elw"/);
  const cleanup = effects[0]();
  t.mock.timers.tick(250);
  await new Promise<void>(resolve => setImmediate(resolve));
  assert.equal(requests.at(-1)?.searchParams.get("product_type"), "elw");
  const result = render();
  assert.match(result, /data-desk-search-result="57JBHH"/);
  assert.match(result, /data-desk-product-badge="elw"[^>]*>ELW</);
  cleanup?.();
});

test("미장 검색은 해외선물 칩을 포함한 4칩을 그리고 선택하면 overseas_fo 필터로 검색해 해외선물 배지를 보여준다", async (t) => {
  const requests: URL[] = [];
  t.mock.method(globalThis, "fetch", async (input: RequestInfo | URL) => {
    const url = new URL(String(input), "http://localhost:3000");
    if (url.pathname === "/api/symbols/status") return Response.json({ total_count: 100, needs_update: false });
    requests.push(url);
    return Response.json({
      partial: false,
      items: [{ code: "NQZ26", name: "E-mini NASDAQ-100 Dec26", exchange: "CME", exchange_name: "시카고상업거래소", product_type: "overseas_fo", product_label: "해외선물" }],
    });
  });
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const windowDescriptor = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    location: new URL("http://localhost:3000/markets"),
    localStorage: { getItem: () => null },
    setTimeout,
    clearTimeout,
  } });
  t.after(() => {
    if (windowDescriptor) Object.defineProperty(globalThis, "window", windowDescriptor);
    else Reflect.deleteProperty(globalThis, "window");
  });
  const states: unknown[] = [];
  const effects: (() => void | (() => void))[] = [];
  let cursor = 0;
  t.mock.method(react, "useState", (initial: unknown) => {
    const slot = cursor++;
    if (!(slot in states)) states[slot] = initial;
    return [states[slot], (value: unknown) => { states[slot] = value; }];
  });
  t.mock.method(react, "useEffect", (effect: () => void | (() => void)) => { effects.push(effect); });
  t.mock.method(react, "useMemo", (compute: () => unknown) => compute());
  t.mock.method(react, "useRef", (initial: unknown) => ({ current: initial }));
  const props: SidebarProps = {
    presentation: US_PRESENTATION,
    items: [{ code: "AAPL", name: "애플", exchange: "NAS", price: null, rate: null }],
    selected: "AAPL", filterVisible: true, filter: "NQ", onSelect() {},
  };
  const render = () => {
    cursor = 0;
    effects.length = 0;
    return renderToStaticMarkup(Sidebar(props));
  };

  props.presentation = US_PRESENTATION;
  const us = render();
  for (const label of ["전체", "주식", "ETF·ETN", "해외선물"]) assert.match(us, new RegExp(`data-desk-product-filter="[a-z_]+"[^>]*>${label}<`));
  assert.match(us, /data-desk-product-filter="overseas_fo"[^>]*>해외선물</);
  props.presentation = KR_PRESENTATION;
  assert.doesNotMatch(render(), /data-desk-product-filter="overseas_fo"/);

  props.presentation = US_PRESENTATION;
  render();
  const filterSlot = states.findIndex(value => (value as { value?: string } | null)?.value === "all");
  assert.ok(filterSlot >= 0);
  states[filterSlot] = { market: "us", value: "overseas_fo" };
  const pressed = render();
  assert.match(pressed, /aria-pressed="true"[^>]*data-desk-product-filter="overseas_fo"/);
  const cleanup = effects[0]();
  t.mock.timers.tick(250);
  await new Promise<void>(resolve => setImmediate(resolve));
  assert.equal(requests.at(-1)?.searchParams.get("product_type"), "overseas_fo");
  const result = render();
  assert.match(result, /data-desk-search-result="NQZ26"/);
  assert.match(result, /data-desk-product-badge="overseas_fo"[^>]*>해외선물</);
  cleanup?.();
});
