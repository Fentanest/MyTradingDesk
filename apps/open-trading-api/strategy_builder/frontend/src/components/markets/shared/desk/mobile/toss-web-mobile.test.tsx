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
