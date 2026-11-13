import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { clearSharedExecutionReads } from "@/lib/api/client";
import { DeskAccountPanel } from "./DeskAccountPanel";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";
import { usDeskLiveAdapter } from "./live/us";

// Synthetic responses at the gateway boundary. Field provenance is recorded in
// P8-UI-R3B-F1/report.md; LS raw -> gateway metadata is also exercised in Go.
for (const broker of ["kiwoom", "ls", "kis", "toss"] as const) {
  test(`R3-B-F1: ${broker} source currencies survive API, desk mapping and rendering`, async () => {
    const original = globalThis.fetch;
    clearSharedExecutionReads();
    const output2 = {
      frcr_buy_amt_smtl2: broker === "toss" ? 0 : "1234.56",
      tot_evlu_pfls_amt: "12.34", tot_pftrt: "1",
      ...(broker === "toss" ? { cash_amount: 250.5, total_eval: 1497.4, valuation_status: "complete" } : { ovrs_rlzt_pfls_amt2: broker === "ls" ? "1364304" : "2.75" }),
      ...(broker === "ls" ? { ovrs_rlzt_pfls_crcy_cd: "KRW", ovrs_rlzt_pfls_label: "원화 환산 평가손익" } : {}),
    };
    globalThis.fetch = async input => {
      const url = String(input);
      if (url.includes("symbols/overseas/search")) return Response.json({ items: [{ symbol: "AAPL", exchange: "NAS" }, { symbol: "IBM", exchange: "NYS" }] });
    if (url.includes("watchlists/overseas")) return Response.json({ status: "success", data: { entries: [{ symbol: "AAPL", exchange: "NAS", name: "Apple" }] } });
      if (url.includes("realtime/prices")) return Response.json({ quotes: [] });
      if (url.includes("account/info")) return Response.json({ status: "success", data: { provider: broker, provider_display: broker, account_no: "***" } });
      if (url.includes("inquire-balance")) {
        assert.equal(new URL(url, "http://fixture").searchParams.get("TR_CRCY_CD"), "USD");
        return Response.json({ rt_cd: "0", output2, output1: [{ ovrs_pdno: "AAPL", ovrs_cblc_qty: "2", ord_psbl_qty: "2", pchs_avg_pric: "617.28", now_pric2: "623.45", ovrs_stck_evlu_amt: "1246.90", frcr_evlu_pfls_amt: "12.34", evlu_pfls_rt: "1", tr_crcy_cd: "USD" }] });
      }
      throw new Error(`Unexpected request ${url}`);
    };
    try {
      const ctx = { code: "AAPL", session: "pre", timeframe: "D" };
      await usDeskLiveAdapter.fetchQuote(ctx);
      const { overlay } = await usDeskLiveAdapter.fetchAccount!(ctx);
      const account = overlay.account!;
      const holdings = overlay.holdings!;
      assert.deepEqual([account.cash, account.buyAmount, account.evalAmount, account.totalEval, account.unrealized, account.realized],
        [broker === "toss" ? 250.5 : null, broker === "toss" ? 0 : 1234.56, 1246.9, broker === "toss" ? 1497.4 : null, 12.34, broker === "ls" ? 1364304 : broker === "toss" ? null : 2.75]);
      const html = renderToStaticMarkup(<DeskAccountPanel presentation={US_PRESENTATION} account={account} holdings={holdings} />);
      const stat = (label: string) => html.match(new RegExp(`<span class="ds-stat-label">${label}</span><span[^>]*>([^<]+)</span>`))?.[1];
      assert.equal(stat(broker === "toss" ? "주문가능 현금" : "예수금"), broker === "toss" ? "250.50 USD" : "— · 일부 미조회");
      assert.equal(stat("매입금액"), broker === "toss" ? "0.00 USD" : "1,234.56 USD");
      assert.equal(stat(broker === "toss" ? "평가금액" : "보유 평가액 · 일부 미조회"), "1,246.90 USD");
      assert.equal(stat(broker === "toss" ? "총 평가" : "총 평가 · 일부 미조회"), broker === "toss" ? "1,497.40 USD" : "— · 일부 미조회");
      assert.equal(stat("평가손익"), "+12.34 USD");
      assert.equal(stat(broker === "ls" ? "원화 환산 평가손익" : broker === "toss" ? "이번 달 실현손익[(]전 시장[)]" : "실현손익"), broker === "ls" ? "+1,364,304원" : broker === "toss" ? "—" : "+2.75 USD");
      for (const value of ["617.28 USD", "623.45 USD", "1,246.90 USD", "+12.34 USD"]) assert.ok(html.includes(value));
      assert.doesNotMatch(html, /1,364,304.00 USD/);
      if (broker === "ls") {
        const kr = renderToStaticMarkup(<DeskAccountPanel presentation={KR_PRESENTATION} account={account} holdings={holdings} />);
        assert.match(kr, /실현손익/);
        assert.match(kr, /1,364,304원/);
        assert.doesNotMatch(kr, /USD|원화 환산 평가손익/);
      }
    } finally {
      globalThis.fetch = original;
      clearSharedExecutionReads();
    }
  });
}
