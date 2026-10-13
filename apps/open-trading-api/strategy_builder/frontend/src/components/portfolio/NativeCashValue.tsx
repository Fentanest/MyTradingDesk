import { nativeCashDisplay } from "./native-display";
import type { DecimalMetric } from "@/lib/api/portfolio-contract";

export function NativeCashValue({ cash, currency }: { cash: DecimalMetric; currency: "KRW" | "USD" }) {
  const display = nativeCashDisplay(cash, currency);
  return <dd title={display.reason}>{display.value}</dd>;
}
