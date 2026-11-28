import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import type { InvestorFlowItem } from "@/lib/api/market";
import { DeskFlowPanel } from "../DeskFlowPanel";
import { DeskPeerPanel } from "../DeskPanels";
import type { MarketPresentation } from "../types";
import { krDeskLiveAdapter } from "./kr";

test("P3E B3: missing quantity and reason survive the API, desk mapping and share table", async () => {
  const reason = "blank or missing KIS fields remain empty";
  const flows: InvestorFlowItem[] = [
    { label: "외국인", netQty: null, netBuy: -1250000, unavailable_reason: reason },
    { label: "개인", netQty: null, netBuy: null, unavailable_reason: reason },
    { label: "기관", netQty: 0, netBuy: 1000000 },
  ];
  const original = globalThis.fetch;
  globalThis.fetch = async (input) => {
    if (String(input).includes("/investor-flow/005930")) {
      return Response.json({ status: "success", data: {
        flows, history: [{ date: "20261002", flows }],
      } });
    }
    throw new Error("unrelated market section unavailable in this fixture");
  };
  try {
    const patch = await krDeskLiveAdapter.fetchFlow!({ code: "005930", session: "J", timeframe: "D" });
    const flow = patch.overlay.flow!;
    assert.match(patch.partialNote ?? "", /한국투자증권 일별 수급/);
    assert.match(patch.partialNote ?? "", /반대편 미등재 수량은 미제공/);
    assert.equal(flow.unit, "주");
    assert.deepEqual(flow.rows?.[0].values, [null, null, 0]);
    assert.deepEqual(flow.rows?.[0].unavailableReasons, [reason, reason, null]);
    assert.match(patch.overlay.peers?.[0].value ?? "", /미제공/);
    assert.equal(Object.hasOwn(patch.overlay.peers![0], "rate"), false);
    assert.equal(patch.overlay.peers![2].rate, 0);
    const peerHtml = renderToStaticMarkup(createElement(DeskPeerPanel, {
      rows: patch.overlay.peers, presentation: { peerLabel: "투자자별 수급" } as MarketPresentation,
    }));
    assert.match(peerHtml, /class="ds-t-right "[^>]*>미제공/);
    assert.match(peerHtml, /class="ds-t-right ds-flat"[^>]*>0<\/td>/);
    assert.doesNotMatch(peerHtml, /ds-up|ds-down|NaN/);
    const html = renderToStaticMarkup(createElement(DeskFlowPanel, {
      data: flow, theme: "light", presentation: {} as MarketPresentation, resizable: false,
    }));
    assert.match(html, /title="자료를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.">미제공<\/td>/);
    assert.ok(!html.includes(reason));
    assert.match(html, />0<\/td>/);
    assert.doesNotMatch(html, /-1,250,000|NaN/);
    // Missing values have neither a line segment nor a last-value point at zero.
    assert.equal((html.match(/d=""/g) ?? []).length, 2);
    assert.equal((html.match(/<circle /g) ?? []).length, 1);
  } finally {
    globalThis.fetch = original;
  }
});
