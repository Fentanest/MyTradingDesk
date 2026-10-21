import { nativeCashDisplay } from "./native-display";
import type { DecimalMetric } from "@/lib/api/portfolio-contract";

export function NativeCashValue({ cash, currency, note }: { cash: DecimalMetric; currency: "KRW" | "USD"; note?: string }) {
  const display = nativeCashDisplay(cash, currency);
  return <dd title={display.reason}>{display.value}{note ? <small> · {note}</small> : null}</dd>;
}
