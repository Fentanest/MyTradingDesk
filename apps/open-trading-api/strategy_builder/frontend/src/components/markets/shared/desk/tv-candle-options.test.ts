import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { candleSeriesOptions } from "@/generated/frontend-shared/design/tokens";
import { tvCandleOptions } from "./DeskChartPanel";

test("TV candles keep visible borders and shared market direction colors for every theme", () => {
  for (const theme of ["light", "dark"] as const) {
    for (const market of ["kr", "us"] as const) {
      const shared = candleSeriesOptions(theme, market);
      const options = tvCandleOptions(theme, market);
      assert.equal(options.borderVisible, true);
      assert.equal(options.upColor, shared.upColor);
      assert.equal(options.downColor, shared.downColor);
      assert.equal(options.borderUpColor, options.upColor);
      assert.equal(options.borderDownColor, options.downColor);
    }
  }
});
