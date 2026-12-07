import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import { DeskEmptyCard } from "./DeskEmptyState";
import { DeskAccountPanel } from "./DeskAccountPanel";
import { DeskHeroStatsBar } from "./DeskFeaturePanels";
import { KR_PRESENTATION } from "./presentation";
import { errorMessage } from "./live/types";
import type { InvestorRestData } from "./DeskInvestorRest";
import type { DeskLiveOverlay } from "./live/types";

// Like account-orders-skeleton.test.ts, execute selected actual source with
// synthetic hook state. No browser, requests, order mutations or new renderer.
const deskPath = "src/components/markets/shared/desk/";
function source(file: string) {
  return ts.createSourceFile(file, readFileSync(deskPath + file, "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
}
function find(root: ts.Node, predicate: (node: ts.Node) => boolean): ts.Node {
  let found: ts.Node | undefined;
  const visit = (node: ts.Node) => {
    if (found) return;
    if (predicate(node)) found = node;
    else ts.forEachChild(node, visit);
  };
  visit(root);
  assert.ok(found, "actual source fragment must exist");
  return found;
}
function execute(code: string, deps: Record<string, unknown>) {
  const js = ts.transpileModule(code, { compilerOptions: {
    target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React,
  } }).outputText;
  return new Function("React", ...Object.keys(deps), js)(React, ...Object.values(deps));
}
const account = {
  id: "fixture", broker: "합성", label: "합성", mode: "실전" as const, accountNo: "***",
  cash: 1234, buyAmount: 0, evalAmount: 0, totalEval: 1234, unrealized: 0, unrealizedRate: 0, realized: 0,
};

test("P8-T4-F1: 잔고 성공 뒤 재조회 실패는 이전 잔고와 마지막 성공 안내를 함께 표시", () => {
  let status = { account: { origin: "live", syncedAt: "11:32:12", error: "" } };
  let overlay: DeskLiveOverlay = { account, holdings: [] };
  const liveSource = source("live/useDeskLiveData.ts");
  const fail = find(liveSource, (n) => ts.isVariableDeclaration(n) && n.name.getText(liveSource) === "fail");
  const failAccount = execute(`const ${fail.getText(liveSource)}; return fail;`, {
    useCallback: (fn: unknown) => fn, adapter: { market: "kr" }, rules: { intradayTodayMode: false }, errorMessage,
    setStatus: (update: (prev: typeof status) => typeof status) => { status = update(status); },
    setOverlay: (update: (prev: DeskLiveOverlay) => DeskLiveOverlay) => { overlay = update(overlay); },
  }) as (domain: string, error: unknown) => void;
  failAccount("account", new Error("HTTP 503 fixture"));
  assert.deepEqual(overlay.account, { ...account, stale: true, staleReason: "조회 실패" }); // SW-INT2: English/HTTP text is not shown
  assert.deepEqual(overlay.holdings, []);
  assert.equal(status.account.syncedAt, "11:32:12");
  const page = source("DeskPage.tsx");
  const button = find(page, (n) => ts.isJsxElement(n) && n.openingElement.tagName.getText(page) === "button" &&
    n.openingElement.attributes.getText(page).includes('aria-controls="desk-live-data-status"'));
  assert.ok(ts.isJsxElement(button.parent));
  const html = execute(`return ${button.parent.getText(page)};`, {
    liveDomains: ["quote"], quoteStreamFresh: true, quoteStreamConnected: true, lastSync: "11:33:00", dataStatusOpen: false,
    setDataStatusOpen() {}, controller: { status }, merged: { account },
    slot: () => ({ phase: status.account.origin === "sample" ? "failed" : "live" }),
  }) as React.ReactElement;
  const rendered = renderToStaticMarkup(html) + renderToStaticMarkup(React.createElement(DeskAccountPanel, {
    presentation: KR_PRESENTATION, account: overlay.account!, holdings: [],
  }));
  assert.match(rendered, /잔고 갱신 실패/);
  assert.match(rendered, /마지막 성공 11:32:12/);
  assert.match(rendered, /1,234원/);
  assert.match(rendered, /계좌 조회 지연 · 이전 조회 자료/);
  assert.doesNotMatch(rendered, /HTTP 503 fixture/);
});

test("P8-T4-F1: success available:false 오류는 유효한 회원사 입력에서도 실패·재시도로 표시", () => {
  const rest = source("DeskInvestorRest.tsx");
  const card = find(rest, (n) => ts.isFunctionDeclaration(n) && n.name?.text === "InvestorRestCard");
  const render = (data: InvestorRestData, query: string) => {
    const component = execute(`${card.getText(rest)}; return InvestorRestCard;`, {
      useState: () => [{ data }, () => {}], useEffect() {}, DeskEmptyCard,
    }) as React.ComponentType<{ surface: string; title: string; query: string; theme: "light"; enabled: boolean }>;
    return renderToStaticMarkup(React.createElement(component, { surface: "member-daily", title: "회원사 종목매매동향", query, theme: "light", enabled: true }));
  };
  // This is the data stored after the success envelope; useEffect is suppressed.
  const data = { available: false, unavailable_reason: "KIS client is unavailable", columns: [], rows: [] };
  const validQuery = "member=00003&from=20261001&to=20261002";
  const error = render(data, validQuery);
  assert.match(error, /조회 실패/);
  assert.match(error, /다시 시도/);
  assert.doesNotMatch(error, /선택해 주세요|아직 제공|KIS/);
  assert.match(render(data, "member=&from=&to="), /선택해 주세요/);
});

test("P8-T4-F1: 실제 주문 가능 수량과 보유 포지션은 2주 단일 접미사", () => {
  const trade = source("DeskTradePanel.tsx");
  const panel = find(trade, (n) => ts.isFunctionDeclaration(n) && n.name?.text === "DeskTradePanel");
  const displayBuyable = find(panel, (n) => ts.isVariableDeclaration(n) && n.name.getText(trade) === "displayBuyable");
  const quantity = find(trade, (n) => ts.isJsxElement(n) && n.getText(trade).includes("state.buyableLoading ?") &&
    n.getText(trade).includes("controller.maxQuantity") && n.getText(trade).startsWith('<span className="ds-data-sm">'));
  // Keep the actual component-local declaration in the extracted JSX scope.
  // A retained display quantity may remain visible while the order bound is 0.
  for (const controller of [{ maxQuantity: 2 }, { maxQuantity: 0, displayBuyable: { quantity: 2 } }]) {
    const html = execute(`const ${displayBuyable.getText(trade)}; return ${quantity.getText(trade)};`, {
      state: { buyableLoading: controller.maxQuantity === 0 }, presentation: KR_PRESENTATION, controller,
    }) as React.ReactElement;
    assert.match(renderToStaticMarkup(html), />2주<\/span>/);
  }
  const footer = renderToStaticMarkup(React.createElement(DeskHeroStatsBar, {
    presentation: KR_PRESENTATION, collapsed: false, onToggle() {},
    position: { qty: 2, orderableQty: 2, avgPrice: 1000, lastPrice: 1000, pnl: 0, pnlRate: 0 },
  }));
  assert.match(footer, /2주/);
  assert.doesNotMatch(footer, /주주/);
});
