import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskAccountPanel } from "./DeskAccountPanel";
import { DeskIntradayPanel } from "./DeskFeaturePanels";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";
import { usDeskLiveAdapter } from "./live/us";

const account = { id: "fixture", broker: "한국투자증권", label: "합성", mode: "실전" as const, accountNo: "***",
  cash: 0, buyAmount: 1234.56, evalAmount: 1234.56, totalEval: 1234.56, unrealized: -0.25, unrealizedRate: -0.02, realized: 0.12 };

test("R3-B: US account preserves cents and currency, KR remains won", () => {
  const html = renderToStaticMarkup(<DeskAccountPanel presentation={US_PRESENTATION} account={account} holdings={[]} />);
  assert.match(html, /1,234.56 USD/); assert.match(html, /0.00 USD/); assert.match(html, /-0.25 USD/); assert.match(html, /0.12 USD/);
  assert.match(renderToStaticMarkup(<DeskAccountPanel presentation={KR_PRESENTATION} account={account} holdings={[]} />), /1,235원/);
});

test("R3-B: observed US intraday data does not turn a normal session note into a fetch error", () => {
  const data = { points: [{ t: "07:00", ts: 1791889200, value: 123, volume: 10, attribution: "confirmed" as const }],
    today: { tradingDate: "2026-10-13", startTs: 1791878400, endTs: 1791892800, asOf: "2026-10-13T12:00:00Z", coverage: "unavailable" as const, status: "raw_source_observation" } };
  const props = { presentation: US_PRESENTATION, data, status: { phase: "live" as const, reason: "전 세션 · ET 04:00~09:30" } };
  const html = renderToStaticMarkup(<DeskIntradayPanel {...props} />);
  assert.match(html, /전 세션/);
  assert.doesNotMatch(html, /자료를 불러오지 못했습니다|현재까지 확인/);
  assert.match(renderToStaticMarkup(<DeskIntradayPanel {...props} status={{ phase: "failed", reason: "timeout" }} />), /조회 실패/);
});

test("R3-B: account broker maps the server provider even when its display says 미지정", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async input => {
    const url = String(input);
    if (url.includes("symbols/overseas/search")) return Response.json({ items: [{ symbol: "AAPL", exchange: "NAS" }, { symbol: "IBM", exchange: "NYS" }] });
    if (url.includes("watchlists/overseas")) return Response.json({ status: "success", data: { entries: [{ symbol: "AAPL", exchange: "NAS", name: "Apple" }] } });
    if (url.includes("realtime/prices")) return Response.json({ quotes: [] });
    if (url.includes("account/info")) return Response.json({ status: "success", data: { provider: "kis", provider_display: "미지정", account_no: "***" } });
    if (url.includes("inquire-balance")) return Response.json({ rt_cd: "0", output1: [], output2: {} });
    throw new Error(`Unexpected request ${url}`);
  };
  try {
    const ctx = { code: "AAPL", session: "pre", timeframe: "D" };
    await usDeskLiveAdapter.fetchQuote(ctx);
    const patch = await usDeskLiveAdapter.fetchAccount!(ctx);
    assert.equal(patch.overlay.account?.broker, "한국투자증권");
  } finally { globalThis.fetch = original; }
});
