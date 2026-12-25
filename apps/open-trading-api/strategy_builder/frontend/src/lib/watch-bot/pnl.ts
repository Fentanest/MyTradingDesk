/** 국장 손익 표현 정본: 양수=빨강, 음수=파랑, 0·미집계=중립. */
export function pnlToneClass(value?: number | null): string {
  if (value == null || Number.isNaN(value) || value === 0) {
    return "text-slate-600 dark:text-slate-300";
  }
  return value > 0
    ? "text-red-600 dark:text-red-400"
    : "text-blue-600 dark:text-blue-400";
}

import type { RiskSeverity } from "./risk";

/** Canonical severity vocabulary lives in risk.ts. */
export type Severity = RiskSeverity;

export function severityToneClass(severity: Severity): string {
  if (severity === "trip") return "text-rose-700 dark:text-rose-300";
  if (severity === "warn") return "text-amber-700 dark:text-amber-300";
  return "text-emerald-700 dark:text-emerald-300";
}

export const PNL_UP_HEX = MARKET_DIRECTION.kr.light.up;
export const PNL_DOWN_HEX = MARKET_DIRECTION.kr.light.down;
export const PNL_FLAT_HEX = WATCH_BOT_ANALYTICS_COLORS.labels;

export function pnlStrokeHex(delta: number): string {
  if (Number.isNaN(delta) || delta === 0) return PNL_FLAT_HEX;
  return delta > 0 ? PNL_UP_HEX : PNL_DOWN_HEX;
}
import {
  MARKET_DIRECTION,
  WATCH_BOT_ANALYTICS_COLORS,
} from "@/generated/frontend-shared/design/tokens";
