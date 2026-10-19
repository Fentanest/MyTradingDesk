import test from "node:test";
import assert from "node:assert/strict";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskMobileHome } from "./DeskMobileHome";
import type { DeskController } from "../useDeskController";

test("Toss mobile keeps official total when web session is absent", () => {
 for (const id of ["kr", "us"]) {
  const controller = {
   presentation: { id, sessions: [], price: (n: number) => String(n) },
   merged: { account: { id: "fixture", broker: "토스증권", accountNo: "fixture", evalAmount: 500, totalEval: 750, totalEvalStatus: "complete", unrealized: 50, unrealizedRate: 10, realized: null } },
   authorityResult: { state: "unavailable" }, activeSession: null, watchlist: [], listSlot: { state: "ready" }, live: {}, filter: "", slot: () => ({}),
  } as unknown as DeskController;
  const html = renderToStaticMarkup(<DeskMobileHome controller={controller} otherMarketHref="/markets" activeVIs={new Map()} onOpenSettings={()=>{}} onOpenSymbol={()=>{}} onOpenAccount={()=>{}} />);
  assert.match(html, /총 평가<\/small><strong>750<\/strong>/);
  assert.doesNotMatch(html, /총자산\(현금·채권 포함\)|주식\+채권/);
  assert.match(html, /이번 달 실현손익\(전 시장\)/);
 }
});
