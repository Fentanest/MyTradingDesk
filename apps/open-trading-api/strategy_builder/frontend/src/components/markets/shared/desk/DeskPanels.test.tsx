import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import test from "node:test";
import type { ComponentProps, MemoExoticComponent, ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskWatchlistSidebar } from "./DeskPanels";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";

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
