import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskOrderbookMetaStrip } from "./DeskPanels";
import { KR_PRESENTATION } from "./presentation";
import type { DeskOrderbookMeta } from "./types";

test("P8-T4-F2: 예상체결량 2는 호가 유무와 관계없이 정확히 2주로 표시", () => {
  const auction = { expectedPrice: 1000, expectedVolume: 2 };
  const meta: DeskOrderbookMeta = {
    ...auction, tradeStrength: null, tradeStrengthStatus: "idle",
    orderbookStrength: null, spread: null, origin: "live", connected: true,
    syncedAt: "11:32:12", orderEntryOnly: false,
  };
  for (const orderbook of [undefined, meta]) {
    const html = renderToStaticMarkup(createElement(DeskOrderbookMetaStrip, {
      presentation: KR_PRESENTATION, auction, meta: orderbook,
    }));
    assert.match(html, /예상체결량<\/span><span[^>]*>2주<\/span>/);
    assert.doesNotMatch(html, /주주/);
  }
});
