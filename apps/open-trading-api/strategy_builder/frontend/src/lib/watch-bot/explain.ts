import type { WatchBotExplainStatus } from "@/types/watch-bot";
import { WATCH_BOT_CHART_INPUTS } from "./stock-chart";

export const EXPLAIN_STATUS_LABEL: Record<WatchBotExplainStatus, string> = {
  met: "충족",
  unmet: "미충족",
  unreached: "미도달",
  error: "오류",
};

/** An unknown status is shown as an error, never as a quiet "unmet". */
export function explainStatus(status: string): WatchBotExplainStatus {
  return status === "met" || status === "unmet" || status === "unreached" ? status : "error";
}

export function explainStatusLabel(status: string): string {
  return EXPLAIN_STATUS_LABEL[explainStatus(status)];
}

export function explainActionLabel(action?: string | null): string {
  switch ((action ?? "").toLowerCase()) {
    case "buy": return "매수";
    case "sell": return "매도";
    default: return "관망";
  }
}

/** A missing or non-finite value is `-`, never `0`. */
export function formatExplainValue(value?: number | null): string {
  if (value == null || !Number.isFinite(value)) return "-";
  return Number.isInteger(value) ? String(value) : String(Number(value.toPrecision(8)));
}

/** Operand as `label 12.5`; the label alone when the value is missing. */
export function formatExplainOperand(label?: string | null, value?: number | null): string {
  const name = (label ?? "").trim();
  const shown = formatExplainValue(value);
  // A constant operand carries its own number as the label.
  if (name !== "" && value != null && Number.isFinite(value) && Number(name) === value) return shown;
  return name === "" ? shown : `${name} ${shown}`;
}

const OPERATOR_LABEL: Record<string, string> = {
  greater_than: ">", less_than: "<", greater_equal: "≥", less_equal: "≤", equal: "=", not_equal: "≠",
  breaks: "돌파", cross_above: "상향 교차", cross_below: "하향 교차", expression: "수식",
};

export function explainOperatorLabel(operator?: string | null): string {
  if (!operator) return "";
  return OPERATOR_LABEL[operator] ?? operator;
}

/** The evaluated bar time in the market's own zone (KST / ET). */
export function formatExplainBarTime(ts: number | null | undefined, market: "kr" | "us"): string {
  if (ts == null || !Number.isFinite(ts)) return "-";
  const zone = WATCH_BOT_CHART_INPUTS[market].zone;
  const parts = new Intl.DateTimeFormat("en-CA", {
    timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", hourCycle: "h23",
  }).formatToParts(new Date(ts * 1000));
  const pick = (type: string) => parts.find(part => part.type === type)?.value ?? "";
  return `${pick("year")}-${pick("month")}-${pick("day")} ${pick("hour")}:${pick("minute")} ${market === "kr" ? "KST" : "ET"}`;
}
