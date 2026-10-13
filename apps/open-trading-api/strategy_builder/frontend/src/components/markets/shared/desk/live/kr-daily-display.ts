import type { DeskCandle } from "../types";
export function krDailyDisplay(rows: DeskCandle[], view: "regular" | "after"): DeskCandle[] {
  return rows.map((row) => {
    const d = row.dailyDisplay;
    if (!d) return row;
    if (view === "after") return { ...row, high:d.after_high??row.high, low:d.after_low??row.low, close:d.after_close??row.close };
    return { ...row, volume:d.regular_volume??0, volumeUnavailable:d.regular_volume==null,
      ...(d.regular_volume==null ? {totalVolumeReference:row.volume}: {}) };
  });
}
