import type { DeskCandle } from "../types";
// KRX D (2026-10-22): price = regular session, volume = whole trading day.
// The regular view is the official bar; only the after view replaces H/L/C.
export function krDailyDisplay(rows: DeskCandle[], view: "regular" | "after"): DeskCandle[] {
  return rows.map((row) => {
    const d = row.dailyDisplay;
    if (!d || view !== "after") return row;
    return { ...row, high:d.after_high??row.high, low:d.after_low??row.low, close:d.after_close??row.close };
  });
}
