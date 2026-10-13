import { formatNumber, formatPercent } from "../../../lib/markets/shared/desk-format";
import { formatSignedMoney } from "../../../lib/watch-bot/format";

export function totalProfitLabel(pnl: number | null | undefined, percent: number | null | undefined, currency: string): string {
  if (currency === "MIXED") return "통화별 합산 불가";
  return `${formatSignedMoney(pnl, currency)}${percent != null && Number.isFinite(percent) ? ` (${formatPercent(percent)})` : ""}`;
}
export function readGapLabel(microseconds: number | string | null | undefined): string {
  if (microseconds == null || String(microseconds).trim() === "") return "—";
  const value = Number(microseconds);
  return Number.isFinite(value) && value >= 0 ? `${formatNumber(value / 1_000_000, 1)}초` : "—";
}
