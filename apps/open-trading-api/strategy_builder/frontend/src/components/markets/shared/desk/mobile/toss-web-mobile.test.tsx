import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import * as React from "react";
import { readFileSync } from "node:fs";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import { DeskMobileHome } from "./DeskMobileHome";
import type { DeskController } from "../useDeskController";
import { webMoney, webRealized, webStateLabel, webTotal, webTimestamp, type TossWebDisplay } from "@/lib/api/toss-web";

test("Toss mobile keeps official total when web session is absent", () => {
 for (const id of ["kr", "us"]) {
  const controller = {
   presentation: { id, sessions: [], price: (n: number) => String(n) },
   merged: { account: { id: "fixture", broker: "토스증권", accountNo: "fixture", evalAmount: 500, totalEval: 750, totalEvalStatus: "complete", unrealized: 50, unrealizedRate: 10, realized: null } },
   authorityResult: { state: "unavailable" }, activeSession: null, watchlist: [], listSlot: { state: "ready" }, live: {}, filter: "", slot: () => ({}),
  } as unknown as DeskController;
  const html = renderToStaticMarkup(<DeskMobileHome controller={controller} otherMarketHref="/markets" activeVIs={new Map()} onOpenSettings={()=>{}} onOpenSymbol={()=>{}} onOpenAccount={()=>{}} />);
  assert.match(html, new RegExp(`총 평가 \\(${id === "us" ? "USD" : "원"}\\)<\\/small><strong>750<\\/strong>`));
  assert.doesNotMatch(html, /총자산\(현금·채권 포함\)|주식\+채권/);
  assert.match(html, /이번 달 실현손익\(전 시장\)/);
  controller.merged.account!.stale = true;
  const delayed = renderToStaticMarkup(<DeskMobileHome controller={controller} otherMarketHref="/markets" activeVIs={new Map()} onOpenSettings={()=>{}} onOpenSymbol={()=>{}} onOpenAccount={()=>{}} />);
  assert.match(delayed, /계좌 조회 지연 · 확인 중 — 이전 조회 자료/);
 }
});

test("국장 모바일 채권은 USD가 없어도 원화 환산 참고값을 표시하고 USD가 있으면 함께 표시", () => {
 // Execute the actual component with synthetic hook state, as in p8-f1-status.test.tsx.
 const file = ts.createSourceFile("DeskMobileHome.tsx", readFileSync("src/components/markets/shared/desk/mobile/DeskMobileHome.tsx", "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
 const component = file.statements.find((node): node is ts.FunctionDeclaration => ts.isFunctionDeclaration(node) && node.name?.text === "DeskMobileHome");
 assert.ok(component);
 const js = ts.transpileModule(component.getText(file).replace(/^export /, ""), { compilerOptions: { target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.React } }).outputText;
 let web: TossWebDisplay = { source: "토스 웹", status: "ok", expiring: false, bonds: { status: "ok", as_of: "2026-10-19T12:00:00Z", data: { evaluatedAmount: { krw: 140000, usd: null } } }, realized: { status: "not_queried", as_of: "", data: null } };
 const Empty = () => null;
 const Component = new Function("React", "Link", "Globe2", "Settings", "DeskWatchlistSidebar", "deskDirClass", "useTossWeb", "webMoney", "webRealized", "webStateLabel", "webTotal", "webTimestamp", `${js}; return DeskMobileHome;`)(React, Empty, Empty, Empty, Empty, () => "", () => web, webMoney, webRealized, webStateLabel, webTotal, webTimestamp) as typeof DeskMobileHome;
 const controller = {
  presentation: { id: "kr", sessions: [], price: (n: number) => String(n) },
  merged: { account: { id: "fixture", broker: "토스증권", accountNo: "fixture", totalEval: 150000, totalEvalStatus: "complete", unrealized: 0, unrealizedRate: 0, realized: null } },
  authorityResult: { state: "unavailable" }, live: {},
 } as unknown as DeskController;
 const render = () => renderToStaticMarkup(<Component controller={controller} otherMarketHref="/markets" activeVIs={new Map()} onOpenSettings={()=>{}} onOpenSymbol={()=>{}} onOpenAccount={()=>{}} />);
 const krwOnly = render();
 assert.match(krwOnly, /채권 평가 합계<\/small><strong>140,000 KRW \(환산 참고값\)<\/strong>/);
 assert.match(krwOnly, /총 평가 \(원\)<\/small><strong>150000<\/strong>/);
 web = { ...web, bonds: { ...web.bonds, data: { evaluatedAmount: { krw: 140000, usd: 100 } } } };
 assert.match(render(), /채권 평가 합계<\/small><strong>140,000 KRW \(환산 참고값\) \/ 100 USD<\/strong>/);
});
