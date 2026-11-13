import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { clearSharedExecutionReads, EXECUTION_BROKER_STORAGE_KEY } from "@/lib/api/client";
import { DeskAccountPanel } from "./DeskAccountPanel";
import { US_PRESENTATION } from "./presentation";
import { revalueDeskPortfolio } from "./live/account-live";
import { usDeskLiveAdapter } from "./live/us";

// Synthetic gateway responses only; execute the actual API -> US adapter -> panel.
for (const fixture of [
  { name: "purchase-null", buy: null, rate: 200 / 1500 * 100, buyText: "미조회", rateText: "+13.33%" },
  { name: "rate-null", buy: 1500, rate: null, buyText: "1,500.00 USD", rateText: "미조회" },
  { name: "numeric", buy: 1500, rate: 200 / 1500 * 100, buyText: "1,500.00 USD", rateText: "+13.33%" },
]) {
  test(`TOSS-DESK-1-F1b ${fixture.name}`, async () => {
    const originalFetch = globalThis.fetch;
    const originalWindow = Object.getOwnPropertyDescriptor(globalThis, "window");
    Object.defineProperty(globalThis, "window", { configurable: true, value: {
      localStorage: { getItem: (key: string) => key === EXECUTION_BROKER_STORAGE_KEY ? "toss" : null },
    } });
    clearSharedExecutionReads();
    globalThis.fetch = async (input, init) => {
      assert.equal(init?.method, "GET");
      assert.equal((init?.headers as Record<string, string>)["X-Execution-Broker"], "toss");
      const url = String(input);
      if (url.includes("symbols/overseas/search")) return Response.json({ items: [{ symbol: "AAPL", exchange: "NAS" }, { symbol: "IBM", exchange: "NYS" }] });
    if (url.includes("watchlists/overseas")) return Response.json({ status: "success", data: { entries: [{ symbol: "AAPL", exchange: "NAS", name: "Apple" }] } });
      if (url.includes("realtime/prices")) return Response.json({ quotes: [] });
      if (url.includes("account/info")) return Response.json({ status: "success", data: { provider: "toss", provider_display: "토스증권", account_no: "***" } });
      if (url.includes("inquire-balance")) return Response.json({ rt_cd: "0",
        output2: { frcr_buy_amt_smtl2: fixture.buy, tot_pftrt: fixture.rate, tot_evlu_pfls_amt: 200 },
        output1: [{ ovrs_pdno: "AAPL", ovrs_cblc_qty: 10, ord_psbl_qty: 10, pchs_avg_pric: 150,
          now_pric2: 170, ovrs_stck_evlu_amt: 1700, frcr_evlu_pfls_amt: 200, evlu_pfls_rt: 200 / 1500 * 100 }],
      });
      throw new Error(`Unexpected request ${url}`);
    };
    try {
      const ctx = { code: "AAPL", session: "regular", timeframe: "D" };
      await usDeskLiveAdapter.fetchQuote(ctx);
      const { overlay } = await usDeskLiveAdapter.fetchAccount!(ctx);
      const account = overlay.account!;
      assert.equal(account.buyAmount, fixture.buy);
      assert.equal(account.unrealizedRate, fixture.rate);
      const html = renderToStaticMarkup(<DeskAccountPanel presentation={US_PRESENTATION} account={account} holdings={overlay.holdings!} />);
      const stat = (label: string) => html.match(new RegExp(`<span class="ds-stat-label">${label}</span><span[^>]*>([^<]+)</span>`))?.[1];
      assert.equal(stat("매입금액"), fixture.buyText);
      assert.equal(stat("평가손익률"), fixture.rateText);
      assert.equal(stat("평가손익"), "+200.00 USD");
      // A valid quote must not turn the missing aggregate denominator/rate into 0%.
      const live = revalueDeskPortfolio({ market: "us", session: "regular", account, holdings: overlay.holdings,
        myPosition: overlay.myPosition, selectedCode: "AAPL", streamAlive: true,
        quotes: { AAPL: { kind: "live_tick", code: "AAPL", price: 170, change: 0, changeRate: 0,
          strength: null, tradeTime: "", ts: 1, axis: "regular", tradingDate: null, source: "ls_sse",
          priceDate: "", quotedAt: 1, observedAt: null, staleReason: "", durableAt: null } },
      });
      assert.equal(live.account?.valuationLive, true);
      assert.equal(live.account?.buyAmount, fixture.buy);
      assert.equal(live.account?.unrealizedRate, fixture.buy === null ? null : fixture.rate);
    } finally {
      globalThis.fetch = originalFetch;
      if (originalWindow) Object.defineProperty(globalThis, "window", originalWindow);
      else Reflect.deleteProperty(globalThis, "window");
      clearSharedExecutionReads();
    }
  });
}
