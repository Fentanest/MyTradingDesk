import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";

import { INDICATORS, RUNTIME_UNSUPPORTED_INDICATOR_IDS } from "./constants";

test("U36/WP1 indicators are executable with their approved output selectors", () => {
  const byId = new Map(INDICATORS.map((definition) => [definition.id, definition]));

  assert.equal(INDICATORS.length, 112);
  assert.equal(RUNTIME_UNSUPPORTED_INDICATOR_IDS.size, 0);
  const manifest = JSON.parse(fs.readFileSync(
    path.resolve(process.cwd(), "../../../../contracts/strategy/manifest.json"), "utf8",
  )) as { ui_indicator_outputs: { id: string; outputs: string[] }[] };
  for (const id of [
    "dema", "tema", "hma", "kama", "alma", "lwma", "trima", "t3", "zlema",
    "wma", "frama", "vidya", "stochrsi", "ppo", "cmo", "ao", "cho", "ultosc",
    "trix", "tsi", "dpo", "kvo", "adxr", "chop", "kst", "coppock", "supertrend",
    "mass_index", "schaff", "fisher", "ad", "adl", "cmf", "mfi", "force", "natr",
    "logr", "bop", "regression", "bollinger", "stochastic", "session_vwap",
    "volume_ema", "turnover", "foreign_net_buy", "inst_net_buy", "retail_net_buy",
  ]) {
    const definition = byId.get(id);
    assert.equal(definition?.implemented, true, id);
    assert.deepEqual(definition?.outputs.map((output) => output.id),
      manifest.ui_indicator_outputs.find((entry) => entry.id === id)?.outputs, id);
  }

  for (const id of [
    "vwap",
    "std",
    "variance",
    "disparity",
    "apo",
    "midpoint",
    "cci",
    "williams_r",
    "midprice",
    "aroon",
    "donchian",
    "keltner",
    "accbands",
    "vortex",
    "pivot",
    "obv",
    "vwma",
    "eom",
    "rvi",
    "ichimoku",
    "augen",
    "volatility_ind",
    "consecutive",
  ]) {
    assert.equal(byId.get(id)?.implemented, true, id);
  }

  assert.equal(byId.get("beta")?.implemented, true);
  assert.equal(byId.get("alpha")?.implemented, true);
});
