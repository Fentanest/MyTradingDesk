import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import type { PricingSettingsRow } from "../../lib/api/pricing";
import { pricingValue, pricingRowLabel, pricingComponentLabel, pricingRounding } from "./pricing-display";

const defaults = JSON.parse(readFileSync(new URL("../../../../../contracts/cost-pricing-defaults.json", import.meta.url), "utf8"));
const etf = defaults.broker_pricing.find((row: {row_id: string}) => row.row_id === "kis.kr.etf.krx");

test("UI-081/083/084 settings rows display names, percent and rounding without changing ratios", () => {
  const row = { ...etf, default: etf, current: etf } as PricingSettingsRow;
  assert.equal(pricingRowLabel(row), "한국투자증권 국내 ETF KRX 매매 수수료");
  assert.equal(pricingComponentLabel("kr_securities_transaction_tax"), "증권거래세");
  assert.equal(pricingValue(row.default), "0.0146527%");
  assert.equal(pricingRowLabel({...row, listing_board: "K_OTC"}), "한국투자증권 국내 ETF KRX 장외시장(K-OTC) 매매 수수료");
  assert.equal(pricingRowLabel({...row, listing_board: "KONEX"}), "한국투자증권 국내 ETF KRX 코넥스 매매 수수료");
  assert.equal(pricingRounding(row.default), "원 단위 절사");
  assert.equal(row.default.notional_rate, "0.000146527");
});

test("UI-082/083 conditional percent, fixed money and unavailable values remain distinct", () => {
  const toss = defaults.broker_pricing.find((row: {row_id: string}) => row.row_id === "toss.us.stock");
  assert.equal(pricingValue(toss), "0.1%");
  assert.equal(toss.rounding_mode, "down");
  assert.equal(toss.rounding_increment, "0.01");
  assert.equal(toss.rules, undefined);
  assert.equal(pricingValue(null), "미적용");
  assert.equal(pricingValue({...etf, notional_rate: null}), "공시 요율 없음");
  assert.equal(pricingValue({...etf, notional_rate: "0"}), "0%");
  assert.equal(pricingValue({...etf, applicability_status: "not_applicable"}), "비과세");
  assert.equal(pricingValue({...etf, notional_rate: "0.0025"}), "0.25%");
  assert.equal(pricingRounding({...etf, rounding_mode: "half_up"}), "원 단위 반올림");
});
