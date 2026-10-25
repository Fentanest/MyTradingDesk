"use client";

import { cn } from "@/lib/utils";
import type { LsRealtimeVI } from "@/lib/api/market";

// VIBadge shows a 변동성완화장치(VI) halt pill on a stock when one is active. With no
// active VI it renders nothing, unless `unverified` — then the absence is not a fact
// (VI 수신 실측 전) and a short muted note says so. The pill never wraps inside: a
// squeezed flex row must move it whole, not break it one character per line.
export function VIBadge({
  vi,
  unverified = false,
  className,
}: {
  vi?: LsRealtimeVI | null;
  unverified?: boolean;
  className?: string;
}) {
  if (!vi || !vi.active) {
    return unverified ? (
      <span className={cn("ds-badge ds-badge--muted whitespace-nowrap", className)} data-vi-unverified="">
        VI 실시간 미검증
      </span>
    ) : null;
  }
  const kind = vi.kind ? `VI ${vi.kind}` : "VI 발동";
  const title = [
    "변동성완화장치 발동",
    vi.trg_price ? `발동가 ${vi.trg_price}` : "",
    vi.time ? `${vi.time}` : "",
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <span
      title={title}
      className={cn(
        "inline-flex items-center gap-1 whitespace-nowrap rounded-full border border-rose-300 bg-rose-50 px-2 py-0.5 text-[11px] font-bold text-rose-700",
        className,
      )}
    >
      <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-rose-500" />
      {kind}
    </span>
  );
}

export default VIBadge;
