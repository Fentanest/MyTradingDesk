/** Labels only. Editing and API transport retain the original decimal ratios. */
import type { PricingChargeFields, PricingSettingsRow } from "../../lib/api/pricing";
import { formatNumber, formatPercentRatio } from "../../lib/markets/shared/desk-format";

const labels: Record<string, string> = {
  kis: "한국투자증권", kiwoom: "키움증권", ls: "LS증권", toss: "토스증권",
  KR: "국내", US: "미국", stock: "주식", ETF: "ETF", ETN: "ETN",
  KRX: "KRX", NXT: "NXT", KOSPI: "코스피", KOSDAQ: "코스닥",
  K_OTC: "장외시장(K-OTC)", KONEX: "코넥스",
  bankis_direct: "뱅키스 계좌", branch_managed: "영업점 관리 계좌", unknown: "뱅키스 계좌(기본)",
  buy: "매수", sell: "매도", "USD/KRW": "달러/원", any: "공통",
};
const components: Record<string, string> = {
  broker_commission: "매매 수수료", fx_conversion_cost: "환전 수수료",
  kr_securities_transaction_tax: "증권거래세", kr_rural_special_tax: "농어촌특별세",
  us_finra_taf: "미국 거래활동 수수료", us_sec_section31: "미국 증권거래 수수료",
};
export const pricingComponentLabel = (id: string) => components[id] ?? "기타 비용";
export function pricingRowLabel(row: PricingSettingsRow): string {
  return [row.broker, row.market, row.instrument_type, row.execution_venue, row.listing_board]
    .filter(value => value && value !== "any").map(value => labels[value!] ?? "기타")
    .concat(pricingComponentLabel(row.component_id)).join(" ");
}
export function pricingRowAxis(row: PricingSettingsRow): string {
  return [row.account_type, row.side, row.currency_pair].filter(value => value && value !== "any")
    .map(value => labels[value!] ?? "기타").join(" · ");
}
function amount(value: string, currency: string): string {
  const number = Number(value);
  return value.trim() && Number.isFinite(number) ? `${formatNumber(number, 6)}${currency === "KRW" ? "원" : ` ${currency}`}` : "미확인";
}
export function pricingRate(value: string): string {
  return value.trim() && Number.isFinite(Number(value)) ? formatPercentRatio(Number(value), 7) : "미확인";
}
export function pricingValue(fields: PricingChargeFields | null): string {
  if (!fields) return "미적용";
  if (fields.applicability_status === "not_applicable") return "비과세";
  if (fields.notional_rate != null) return pricingRate(fields.notional_rate);
  if (fields.per_share != null) return `${amount(fields.per_share, fields.currency)}/주`;
  if (fields.fixed != null) return amount(fields.fixed, fields.currency);
  if (fields.rules?.length) return fields.rules.map(rule => {
    const charge = rule.charge.notional_rate != null ? pricingRate(rule.charge.notional_rate)
      : rule.charge.fixed != null ? amount(rule.charge.fixed, fields.currency) : "미확인";
    return `${rule.otherwise ? "그 외" : `${amount(rule.when?.notional_lte ?? "", fields.currency)} 이하`} ${charge}`;
  }).join(" / ");
  return "공시 요율 없음";
}
export function pricingRounding(fields: PricingChargeFields): string {
  const mode = ({ half_up: "반올림", down: "절사", up: "올림" } as Record<string, string>)[fields.rounding_mode] ?? "처리 기준 미확인";
  return `${fields.currency === "KRW" && fields.rounding_increment === "1" ? "원" : amount(fields.rounding_increment, fields.currency)} 단위 ${mode}`;
}

// Exact decimal-point shift on decimal strings (no floating point): rates are typed
// and shown in percent, and carried to the gateway as ratios.
function shiftDecimal(value: string, places: number): string | null {
  const match = /^(\d*)(?:\.(\d*))?$/.exec(value.trim());
  if (!match || (match[1] === "" && (match[2] ?? "") === "")) return null;
  const whole = match[1] || "0";
  let digits = whole + (match[2] ?? "");
  let point = whole.length + places;
  if (point < 0) { digits = "0".repeat(-point) + digits; point = 0; }
  if (point > digits.length) digits += "0".repeat(point - digits.length);
  const integer = digits.slice(0, point).replace(/^0+(?=\d)/, "") || "0";
  const fraction = digits.slice(point).replace(/0+$/, "");
  return fraction ? `${integer}.${fraction}` : integer;
}
/** "0.0036396" (%) → "0.000036396"; null unless 0 ≤ value < 100. */
export function percentToRatio(percent: string): string | null {
  const ratio = shiftDecimal(percent, -2);
  return ratio != null && /^0(\.|$)/.test(ratio) ? ratio : null; // integer part 0 ⇔ below 100%, compared as text
}
/** "0.00015" → "0.015" (%). */
export const ratioToPercent = (ratio: string): string | null => shiftDecimal(ratio, 2);
